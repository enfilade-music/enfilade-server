package webdav

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

// Config configures a read-only WebDAV storage provider (Nextcloud, ownCloud, Apache, etc.).
type Config struct {
	BaseURL    string
	Username   string
	Password   string
	HTTPClient *http.Client
}

// Provider implements port.StorageProvider over WebDAV (RFC 4918).
type Provider struct {
	base   *url.URL
	user   string
	pass   string
	client *http.Client
}

// New validates BaseURL and returns a WebDAV Provider.
func New(cfg Config) (*Provider, error) {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil, fmt.Errorf("%w: webdav base URL is required", domain.ErrValidation)
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%w: invalid webdav base URL", domain.ErrValidation)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	cl := cfg.HTTPClient
	if cl == nil {
		cl = &http.Client{Timeout: 30 * time.Second}
	}
	return &Provider{base: u, user: cfg.Username, pass: cfg.Password, client: cl}, nil
}

func (p *Provider) Type() string { return "webdav" }

func (p *Provider) Capabilities() port.Capabilities {
	return port.Capabilities{
		RangeReads:     true,
		RandomAccess:   false,
		ChangeCursor:   false,
		ContentHashes:  false,
		ConsistentStat: true,
		Writable:       false,
		MaxConcurrency: 4,
	}
}

func (p *Provider) HealthCheck(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	req, err := p.newRequest(ctx, "PROPFIND", "", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Depth", "0")
	resp, err := p.client.Do(req)
	if err != nil {
		return mapNetErr(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return mapStatusErr(resp.StatusCode)
}

type multistatus struct {
	Responses []davResponse `xml:"response"`
}

type davResponse struct {
	Href     string    `xml:"href"`
	Propstat []davProp `xml:"propstat"`
}

type davProp struct {
	Status string `xml:"status"`
	Prop   struct {
		DisplayName   string `xml:"displayname"`
		ContentLength string `xml:"getcontentlength"`
		ContentType   string `xml:"getcontenttype"`
		ETag          string `xml:"getetag"`
		LastModified  string `xml:"getlastmodified"`
		ResourceType  struct {
			Collection *struct{} `xml:"collection"`
		} `xml:"resourcetype"`
	} `xml:"prop"`
}

func (p *Provider) List(ctx context.Context, opts port.ListOptions) (port.ListResult, error) {
	if err := ctx.Err(); err != nil {
		return port.ListResult{}, err
	}
	prefix := cleanKeyAllowEmpty(opts.Prefix)
	if strings.Contains(prefix, "..") {
		return port.ListResult{}, domain.ErrPermissionDenied
	}

	var all []port.ObjectMeta
	visited := make(map[string]struct{})
	if err := p.walk(ctx, prefix, opts.Recursive, visited, &all); err != nil {
		return port.ListResult{}, err
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Key < all[j].Key })

	offset := 0
	if opts.Cursor != "" {
		n, err := strconv.Atoi(opts.Cursor)
		if err != nil || n < 0 || n > len(all) {
			return port.ListResult{}, fmt.Errorf("%w: invalid cursor", domain.ErrValidation)
		}
		offset = n
	}
	if opts.Limit <= 0 || offset+opts.Limit >= len(all) {
		return port.ListResult{Objects: all[offset:], Complete: true}, nil
	}
	next := offset + opts.Limit
	return port.ListResult{Objects: all[offset:next], NextCursor: strconv.Itoa(next), Complete: false}, nil
}

func (p *Provider) walk(ctx context.Context, dirKey string, recursive bool, visited map[string]struct{}, out *[]port.ObjectMeta) error {
	if _, seen := visited[dirKey]; seen {
		return nil
	}
	visited[dirKey] = struct{}{}

	req, err := p.newRequest(ctx, "PROPFIND", dirKey, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Depth", "1")
	resp, err := p.client.Do(req)
	if err != nil {
		return mapNetErr(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mapStatusErr(resp.StatusCode)
	}

	var ms multistatus
	if err := xml.NewDecoder(resp.Body).Decode(&ms); err != nil {
		return fmt.Errorf("decode webdav PROPFIND: %w", err)
	}

	var subdirs []string
	for _, r := range ms.Responses {
		key := p.hrefToKey(r.Href)
		if key == "" || key == dirKey {
			continue
		}
		meta := port.ObjectMeta{Key: key, Size: -1}
		for _, ps := range r.Propstat {
			if !strings.Contains(ps.Status, "200") && ps.Status != "" {
				continue
			}
			meta.IsDir = ps.Prop.ResourceType.Collection != nil
			if !meta.IsDir {
				if sz, err := strconv.ParseInt(strings.TrimSpace(ps.Prop.ContentLength), 10, 64); err == nil {
					meta.Size = sz
				}
			}
			meta.ContentType = strings.TrimSpace(ps.Prop.ContentType)
			meta.ETag = strings.Trim(strings.TrimSpace(ps.Prop.ETag), `"`)
			if lm := strings.TrimSpace(ps.Prop.LastModified); lm != "" {
				if t, err := http.ParseTime(lm); err == nil {
					meta.ModTime = t.UTC()
				}
			}
		}
		*out = append(*out, meta)
		if meta.IsDir && recursive {
			subdirs = append(subdirs, key)
		}
	}

	for _, sd := range subdirs {
		if err := p.walk(ctx, sd, true, visited, out); err != nil {
			return err
		}
	}
	return nil
}

func (p *Provider) Stat(ctx context.Context, key string) (port.ObjectMeta, error) {
	if err := ctx.Err(); err != nil {
		return port.ObjectMeta{}, err
	}
	clean, err := validateKey(key)
	if err != nil {
		return port.ObjectMeta{}, err
	}
	req, err := p.newRequest(ctx, http.MethodHead, clean, nil)
	if err != nil {
		return port.ObjectMeta{}, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return port.ObjectMeta{}, mapNetErr(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return port.ObjectMeta{}, mapStatusErr(resp.StatusCode)
	}
	var mt time.Time
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		if t, err := http.ParseTime(lm); err == nil {
			mt = t.UTC()
		}
	}
	return port.ObjectMeta{
		Key:         clean,
		Size:        resp.ContentLength,
		ModTime:     mt,
		ETag:        strings.Trim(resp.Header.Get("ETag"), `"`),
		ContentType: resp.Header.Get("Content-Type"),
	}, nil
}

func (p *Provider) Open(ctx context.Context, key string, rng *port.ByteRange) (port.StreamHandle, error) {
	if err := ctx.Err(); err != nil {
		return port.StreamHandle{}, err
	}
	clean, err := validateKey(key)
	if err != nil {
		return port.StreamHandle{}, err
	}
	req, err := p.newRequest(ctx, http.MethodGet, clean, nil)
	if err != nil {
		return port.StreamHandle{}, err
	}
	if rng != nil {
		if rng.End >= 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", rng.Start, rng.End))
		} else {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", rng.Start))
		}
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return port.StreamHandle{}, mapNetErr(ctx, err)
	}
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		_ = resp.Body.Close()
		return port.StreamHandle{}, domain.ErrInvalidRange
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		_ = resp.Body.Close()
		return port.StreamHandle{}, mapStatusErr(resp.StatusCode)
	}
	if rng != nil && resp.StatusCode == http.StatusOK {
		_ = resp.Body.Close()
		return port.StreamHandle{}, domain.ErrRangeNotSupported
	}

	handle := port.StreamHandle{
		Body:        resp.Body,
		Size:        resp.ContentLength,
		ContentType: resp.Header.Get("Content-Type"),
		ETag:        strings.Trim(resp.Header.Get("ETag"), `"`),
		Partial:     resp.StatusCode == http.StatusPartialContent,
	}
	if handle.Partial {
		start, end, total := parseContentRange(resp.Header.Get("Content-Range"))
		handle.RangeStart = start
		handle.RangeEnd = end
		if total > 0 {
			handle.Size = total
		}
	} else if handle.Size > 0 {
		handle.RangeEnd = handle.Size - 1
	}
	return handle, nil
}

func (p *Provider) Close() error { return nil }

func (p *Provider) newRequest(ctx context.Context, method, key string, body io.Reader) (*http.Request, error) {
	u := *p.base
	if key != "" {
		u.Path = p.base.Path + "/" + escapePath(key)
	} else if u.Path == "" {
		u.Path = "/"
	}
	if method == "PROPFIND" && !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if p.user != "" || p.pass != "" {
		req.SetBasicAuth(p.user, p.pass)
	}
	return req, nil
}

func (p *Provider) hrefToKey(href string) string {
	u, err := url.Parse(href)
	rawPath := href
	if err == nil {
		rawPath = u.Path
	}
	decoded, err := url.PathUnescape(rawPath)
	if err == nil {
		rawPath = decoded
	}
	rel := strings.TrimPrefix(rawPath, p.base.Path)
	return strings.Trim(path.Clean("/"+rel), "/")
}

func validateKey(key string) (string, error) {
	if strings.TrimSpace(key) == "" || strings.ContainsRune(key, 0) {
		return "", fmt.Errorf("%w: invalid key", domain.ErrValidation)
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == ".." {
			return "", domain.ErrPermissionDenied
		}
	}
	return strings.Trim(path.Clean("/"+key), "/"), nil
}

func cleanKeyAllowEmpty(key string) string {
	if strings.TrimSpace(key) == "" {
		return ""
	}
	return strings.Trim(path.Clean("/"+key), "/")
}

func escapePath(key string) string {
	parts := strings.Split(key, "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}

func parseContentRange(header string) (start, end, total int64) {
	// Format: bytes 2-5/24
	if !strings.HasPrefix(header, "bytes ") {
		return 0, 0, -1
	}
	spec := strings.TrimPrefix(header, "bytes ")
	slash := strings.SplitN(spec, "/", 2)
	if len(slash) != 2 {
		return 0, 0, -1
	}
	total, _ = strconv.ParseInt(slash[1], 10, 64)
	bounds := strings.SplitN(slash[0], "-", 2)
	if len(bounds) != 2 {
		return 0, 0, total
	}
	start, _ = strconv.ParseInt(bounds[0], 10, 64)
	end, _ = strconv.ParseInt(bounds[1], 10, 64)
	return start, end, total
}

func mapStatusErr(code int) error {
	switch code {
	case http.StatusNotFound:
		return domain.ErrNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		return domain.ErrAuthExpired
	case http.StatusTooManyRequests:
		return domain.ErrRateLimited
	case http.StatusRequestedRangeNotSatisfiable:
		return domain.ErrInvalidRange
	default:
		return fmt.Errorf("%w: http %d", domain.ErrUnavailable, code)
	}
}

func mapNetErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%w: %v", domain.ErrUnavailable, err)
}
