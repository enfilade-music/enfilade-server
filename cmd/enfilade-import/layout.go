package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/enfilade-music/enfilade-server/internal/domain"
)

var audioExts = map[string]bool{
	".mp3":  true,
	".m4a":  true,
	".aac":  true,
	".alac": true,
	".flac": true,
	".ogg":  true,
	".opus": true,
	".wav":  true,
}

// IsAudioFile reports whether path has a supported audio extension.
// DRM-protected .m4p files are intentionally excluded.
func IsAudioFile(path string) bool {
	return audioExts[strings.ToLower(filepath.Ext(path))]
}

// SanitizeSegment cleans a metadata tag for safe use as a single path segment.
// It strips path separators, control characters, traversal sequences, and
// Windows/macOS/Linux problematic punctuation.
func SanitizeSegment(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fallback
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case unicode.IsControl(r):
			continue
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	out = strings.Trim(out, ".")
	out = strings.TrimSpace(out)
	if out == "" || out == "." || out == ".." {
		return fallback
	}
	// Limit byte length safely for common filesystems (ext4/APFS 255-byte limit).
	if len(out) > 120 {
		out = strings.TrimSpace(out[:120])
	}
	return out
}

// FormatDestRelPath computes the normalized relative path:
//   Artist/Album/01 Title.ext
//   Artist/Album/2-01 Title.ext (when DiscNumber > 1)
func FormatDestRelPath(meta domain.ExtractedMetadata, srcPath string) string {
	ext := strings.ToLower(filepath.Ext(srcPath))
	base := strings.TrimSuffix(filepath.Base(srcPath), filepath.Ext(srcPath))

	artistRaw := strings.TrimSpace(meta.AlbumArtist)
	if artistRaw == "" {
		artistRaw = strings.TrimSpace(meta.Artist)
	}
	artist := SanitizeSegment(artistRaw, "Unknown Artist")
	album := SanitizeSegment(meta.Album, "Unknown Album")
	title := SanitizeSegment(meta.Title, SanitizeSegment(base, "Untitled"))

	var filename string
	switch {
	case meta.DiscNumber > 1 && meta.TrackNumber > 0:
		filename = fmt.Sprintf("%d-%02d %s%s", meta.DiscNumber, meta.TrackNumber, title, ext)
	case meta.TrackNumber > 0:
		filename = fmt.Sprintf("%02d %s%s", meta.TrackNumber, title, ext)
	default:
		filename = fmt.Sprintf("%s%s", title, ext)
	}
	return filepath.Join(artist, album, filename)
}

// RemoteDest represents a parsed user@host:/path destination.
type RemoteDest struct {
	Host string
	Path string
}

// ParseRemoteDest parses an SSH/rsync remote spec (host:/path or user@host:/path).
// Returns ok=false for local filesystem paths.
func ParseRemoteDest(dest string) (RemoteDest, bool) {
	if strings.HasPrefix(dest, "/") || strings.HasPrefix(dest, "./") || strings.HasPrefix(dest, "../") {
		return RemoteDest{}, false
	}
	idx := strings.IndexByte(dest, ':')
	if idx <= 0 {
		return RemoteDest{}, false
	}
	host := dest[:idx]
	remotePath := dest[idx+1:]
	if strings.ContainsAny(host, `/\`) || remotePath == "" {
		return RemoteDest{}, false
	}
	return RemoteDest{Host: host, Path: remotePath}, true
}
