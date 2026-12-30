package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

// Provider serves read-only objects from a local filesystem directory (including mounted NAS shares).
type Provider struct {
	root string
}

// New validates root exists and is a directory, resolving symlinks on the root itself.
func New(root string) (*Provider, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("%w: storage root must not be empty", domain.ErrValidation)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve storage root: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrUnavailable, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, mapOSError(err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: storage root %q is not a directory", domain.ErrValidation, root)
	}
	return &Provider{root: resolved}, nil
}

func (p *Provider) Type() string { return "local" }

func (p *Provider) Capabilities() port.Capabilities {
	return port.Capabilities{
		RangeReads:     true,
		RandomAccess:   true,
		ChangeCursor:   false,
		ContentHashes:  false,
		ConsistentStat: true,
		Writable:       false,
		MaxConcurrency: 8,
	}
}

func (p *Provider) HealthCheck(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Stat(p.root)
	if err != nil {
		return mapOSError(err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: root is not a directory", domain.ErrUnavailable)
	}
	return nil
}

func (p *Provider) List(ctx context.Context, opts port.ListOptions) (port.ListResult, error) {
	if err := ctx.Err(); err != nil {
		return port.ListResult{}, err
	}

	startDir := p.root
	if opts.Prefix != "" {
		resolved, err := p.resolveKey(opts.Prefix)
		if err != nil {
			return port.ListResult{}, err
		}
		startDir = resolved
	}

	var all []port.ObjectMeta
	walkFn := func(path string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			return mapOSError(err)
		}
		if path == startDir {
			return nil
		}
		if d.IsDir() && !opts.Recursive {
			rel, relErr := filepath.Rel(p.root, path)
			if relErr != nil {
				return relErr
			}
			all = append(all, port.ObjectMeta{Key: filepath.ToSlash(rel), IsDir: true, Size: -1})
			return fs.SkipDir
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return mapOSError(infoErr)
		}
		rel, relErr := filepath.Rel(p.root, path)
		if relErr != nil {
			return relErr
		}
		size := info.Size()
		if info.IsDir() {
			size = -1
		}
		all = append(all, port.ObjectMeta{
			Key:         filepath.ToSlash(rel),
			Size:        size,
			ModTime:     info.ModTime().UTC(),
			ContentType: detectContentType(rel, info.IsDir()),
			IsDir:       info.IsDir(),
		})
		return nil
	}

	if err := filepath.WalkDir(startDir, walkFn); err != nil {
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

	limit := opts.Limit
	if limit <= 0 || offset+limit >= len(all) {
		return port.ListResult{Objects: all[offset:], Complete: true}, nil
	}

	next := offset + limit
	return port.ListResult{
		Objects:    all[offset:next],
		NextCursor: strconv.Itoa(next),
		Complete:   false,
	}, nil
}

func (p *Provider) Stat(ctx context.Context, key string) (port.ObjectMeta, error) {
	if err := ctx.Err(); err != nil {
		return port.ObjectMeta{}, err
	}
	full, err := p.resolveKey(key)
	if err != nil {
		return port.ObjectMeta{}, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return port.ObjectMeta{}, mapOSError(err)
	}
	rel, err := filepath.Rel(p.root, full)
	if err != nil {
		return port.ObjectMeta{}, err
	}
	size := info.Size()
	if info.IsDir() {
		size = -1
	}
	return port.ObjectMeta{
		Key:         filepath.ToSlash(rel),
		Size:        size,
		ModTime:     info.ModTime().UTC(),
		ContentType: detectContentType(rel, info.IsDir()),
		IsDir:       info.IsDir(),
	}, nil
}

func (p *Provider) Open(ctx context.Context, key string, rng *port.ByteRange) (port.StreamHandle, error) {
	if err := ctx.Err(); err != nil {
		return port.StreamHandle{}, err
	}
	full, err := p.resolveKey(key)
	if err != nil {
		return port.StreamHandle{}, err
	}
	f, err := os.Open(full)
	if err != nil {
		return port.StreamHandle{}, mapOSError(err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return port.StreamHandle{}, mapOSError(err)
	}
	if info.IsDir() {
		_ = f.Close()
		return port.StreamHandle{}, fmt.Errorf("%w: cannot open directory", domain.ErrValidation)
	}

	size := info.Size()
	handle := port.StreamHandle{
		Body:        f,
		Size:        size,
		RangeStart:  0,
		RangeEnd:    size - 1,
		ContentType: detectContentType(key, false),
		Partial:     false,
	}

	if rng != nil {
		start := rng.Start
		end := rng.End
		if end == -1 || end >= size {
			end = size - 1
		}
		if start < 0 || start >= size || end < start {
			_ = f.Close()
			return port.StreamHandle{}, domain.ErrInvalidRange
		}
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			_ = f.Close()
			return port.StreamHandle{}, err
		}
		length := end - start + 1
		handle.Body = &limitedReadCloser{Reader: io.LimitReader(f, length), Closer: f}
		handle.RangeStart = start
		handle.RangeEnd = end
		handle.Partial = true
	}

	return handle, nil
}

func (p *Provider) Close() error { return nil }

func (p *Provider) resolveKey(key string) (string, error) {
	if key == "" || key == "." || strings.ContainsRune(key, 0) {
		return "", fmt.Errorf("%w: invalid object key", domain.ErrValidation)
	}
	clean := filepath.Clean(filepath.FromSlash(key))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: path traversal rejected", domain.ErrPermissionDenied)
	}
	candidate := filepath.Join(p.root, clean)

	// Verify lexical containment first.
	rel, err := filepath.Rel(p.root, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: path outside storage root", domain.ErrPermissionDenied)
	}

	// If the path exists, also verify symlink-resolved containment.
	if resolved, err := filepath.EvalSymlinks(candidate); err == nil {
		relResolved, rerr := filepath.Rel(p.root, resolved)
		if rerr != nil || relResolved == ".." || strings.HasPrefix(relResolved, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("%w: symlink escapes storage root", domain.ErrPermissionDenied)
		}
		return resolved, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", mapOSError(err)
	}

	return candidate, nil
}

type limitedReadCloser struct {
	io.Reader
	io.Closer
}

func detectContentType(name string, isDir bool) string {
	if isDir {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".flac":
		return "audio/flac"
	case ".opus":
		return "audio/opus"
	case ".m4a":
		return "audio/mp4"
	case ".aac":
		return "audio/aac"
	case ".mp3":
		return "audio/mpeg"
	case ".ogg":
		return "audio/ogg"
	case ".wav":
		return "audio/wav"
	default:
		if ct := mime.TypeByExtension(ext); ct != "" {
			return ct
		}
		return "application/octet-stream"
	}
}

func mapOSError(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return domain.ErrNotFound
	case errors.Is(err, os.ErrPermission):
		return domain.ErrPermissionDenied
	default:
		return err
	}
}
