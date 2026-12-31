package s3

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

// Config configures a read-only S3-compatible storage provider
// (AWS S3, Cloudflare R2, Backblaze B2, MinIO, etc.).
type Config struct {
	Endpoint   string // e.g. https://s3.amazonaws.com or https://<acct>.r2.cloudflarestorage.com
	Bucket     string
	Region     string
	AccessKey  string
	SecretKey  string
	PathStyle  bool
	HTTPClient *http.Client
}

// Provider implements port.StorageProvider using pure-Go SigV4 S3 requests.
type Provider struct {
	base      *url.URL
	bucket    string
	region    string
	accessKey string
	secretKey string
	pathStyle bool
	client    *http.Client
}

// New validates Config and returns an S3-compatible Provider.
func New(cfg Config) (*Provider, error) {
	if strings.TrimSpace(cfg.Endpoint) == "" || strings.TrimSpace(cfg.Bucket) == "" {
		return nil, fmt.Errorf("%w: s3 endpoint and bucket are required", domain.ErrValidation)
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%w: invalid s3 endpoint", domain.ErrValidation)
	}
	cl := cfg.HTTPClient
	if cl == nil {
		cl = &http.Client{
			// No total request Timeout so long lossless audio streams are never cut off;
			// metadata operations apply their own bounded context deadlines.
			Transport: &http.Transport{
				DialContext: (&net.Dialer{
					Timeout:   10 * time.Second,
					KeepAlive: 30 * time.Second,
				}).DialContext,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 30 * time.Second,
				IdleConnTimeout:       90 * time.Second,
				MaxIdleConnsPerHost:   16,
			},
		}
	}
	return &Provider{
		base:      u,
		bucket:    cfg.Bucket,
		region:    cfg.Region,
		accessKey: cfg.AccessKey,
		secretKey: cfg.SecretKey,
		pathStyle: cfg.PathStyle,
		client:    cl,
	}, nil
}

func (p *Provider) Type() string { return "s3" }

func (p *Provider) Capabilities() port.Capabilities {
	return port.Capabilities{
		RangeReads:     true,
		RandomAccess:   false,
		ChangeCursor:   false,
		ContentHashes:  true, // ETag (note: multipart ETags are not plain MD5)
		ConsistentStat: true,
		Writable:       false,
		MaxConcurrency: 8,
	}
}

func (p *Provider) HealthCheck(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := withDefaultTimeout(ctx, 10*time.Second)
	defer cancel()
	q := url.Values{"list-type": {"2"}, "max-keys": {"1"}}
	req, err := p.newRequest(ctx, http.MethodGet, "", q)
	if err != nil {
		return err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return mapNetErr(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	return mapStatusErr(resp.StatusCode)
}

type listBucketResultV2 struct {
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
	Contents              []struct {
		Key          string `xml:"Key"`
		Size         int64  `xml:"Size"`
		ETag         string `xml:"ETag"`
		LastModified string `xml:"LastModified"`
	} `xml:"Contents"`
}

func (p *Provider) List(ctx context.Context, opts port.ListOptions) (port.ListResult, error) {
	if err := ctx.Err(); err != nil {
		return port.ListResult{}, err
	}
	ctx, cancel := withDefaultTimeout(ctx, 30*time.Second)
	defer cancel()
	q := url.Values{"list-type": {"2"}}
	if opts.Prefix != "" {
		q.Set("prefix", strings.TrimLeft(opts.Prefix, "/"))
	}
	if opts.Cursor != "" {
		q.Set("continuation-token", opts.Cursor)
	}
	if opts.Limit > 0 {
		q.Set("max-keys", strconv.Itoa(opts.Limit))
	}
	if !opts.Recursive {
		q.Set("delimiter", "/")
	}

	req, err := p.newRequest(ctx, http.MethodGet, "", q)
	if err != nil {
		return port.ListResult{}, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return port.ListResult{}, mapNetErr(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return port.ListResult{}, mapStatusErr(resp.StatusCode)
	}

	var parsed listBucketResultV2
	if err := xml.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return port.ListResult{}, fmt.Errorf("decode s3 ListObjectsV2: %w", err)
	}

	objs := make([]port.ObjectMeta, 0, len(parsed.Contents))
	for _, c := range parsed.Contents {
		var mt time.Time
		if t, err := time.Parse(time.RFC3339, c.LastModified); err == nil {
			mt = t.UTC()
		}
		objs = append(objs, port.ObjectMeta{
			Key:     c.Key,
			Size:    c.Size,
			ETag:    strings.Trim(c.ETag, `"`),
			ModTime: mt,
		})
	}
	return port.ListResult{
		Objects:    objs,
		NextCursor: parsed.NextContinuationToken,
		Complete:   !parsed.IsTruncated,
	}, nil
}

func (p *Provider) Stat(ctx context.Context, key string) (port.ObjectMeta, error) {
	if err := ctx.Err(); err != nil {
		return port.ObjectMeta{}, err
	}
	ctx, cancel := withDefaultTimeout(ctx, 10*time.Second)
	defer cancel()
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

func withDefaultTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

func (p *Provider) newRequest(ctx context.Context, method, key string, q url.Values) (*http.Request, error) {
	u := *p.base
	if p.pathStyle {
		u.Path = strings.TrimRight(p.base.Path, "/") + "/" + url.PathEscape(p.bucket)
		if key != "" {
			u.Path += "/" + escapePath(key)
		}
	} else {
		u.Host = p.bucket + "." + p.base.Host
		u.Path = "/"
		if key != "" {
			u.Path += escapePath(key)
		}
	}
	if len(q) > 0 {
		u.RawQuery = q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
	if err != nil {
		return nil, err
	}
	signV4(req, p.accessKey, p.secretKey, p.region, time.Now().UTC())
	return req, nil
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

func escapePath(key string) string {
	parts := strings.Split(key, "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}

func parseContentRange(header string) (start, end, total int64) {
	if !strings.HasPrefix(header, "bytes ") {
		return 0, 0, -1
	}
	slash := strings.SplitN(strings.TrimPrefix(header, "bytes "), "/", 2)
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
