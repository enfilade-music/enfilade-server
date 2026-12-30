package ffprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/enfilade-music/enfilade-server/internal/domain"
)

// Extractor extracts audio metadata and cover art via ffprobe/ffmpeg.
// Supports FLAC, MP3, OGG, Opus, WAV, M4A (AAC-LC & ALAC incl. iTunes tags),
// and raw ADTS AAC files.
type Extractor struct {
	FFprobePath string
	FFmpegPath  string
}

// New returns an Extractor using ffprobe and ffmpeg from PATH.
func New() *Extractor {
	return &Extractor{
		FFprobePath: "ffprobe",
		FFmpegPath:  "ffmpeg",
	}
}

type probeOutput struct {
	Format struct {
		FormatName string            `json:"format_name"`
		Duration   string            `json:"duration"`
		BitRate    string            `json:"bit_rate"`
		Tags       map[string]string `json:"tags"`
	} `json:"format"`
	Streams []struct {
		CodecType     string            `json:"codec_type"`
		CodecName     string            `json:"codec_name"`
		SampleRate    string            `json:"sample_rate"`
		Channels      int               `json:"channels"`
		BitRate       string            `json:"bit_rate"`
		BitsPerSample int               `json:"bits_per_sample"`
		BitsPerRaw    string            `json:"bits_per_raw_sample"`
		Disposition   map[string]int    `json:"disposition"`
		Tags          map[string]string `json:"tags"`
	} `json:"streams"`
}

func (e *Extractor) Extract(ctx context.Context, path string) (domain.ExtractedMetadata, error) {
	cmd := exec.CommandContext(ctx, e.FFprobePath,
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		path,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return domain.ExtractedMetadata{}, fmt.Errorf("ffprobe %q: %w (%s)", filepath.Base(path), err, strings.TrimSpace(stderr.String()))
	}

	var out probeOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		return domain.ExtractedMetadata{}, fmt.Errorf("parse ffprobe json: %w", err)
	}

	var meta domain.ExtractedMetadata
	var audioFound bool
	mergedTags := make(map[string]string)

	for k, v := range out.Format.Tags {
		mergedTags[strings.ToLower(k)] = strings.TrimSpace(v)
	}

	for _, s := range out.Streams {
		if s.CodecType == "video" && s.Disposition["attached_pic"] == 1 {
			meta.HasCoverArt = true
			continue
		}
		if s.CodecType == "audio" && !audioFound {
			audioFound = true
			meta.Codec = strings.ToLower(s.CodecName)
			meta.Channels = s.Channels
			if sr, err := strconv.Atoi(s.SampleRate); err == nil {
				meta.SampleRate = sr
			}
			if br, err := strconv.Atoi(s.BitRate); err == nil && br > 0 {
				meta.BitrateKBPS = br / 1000
			}
			if s.BitsPerSample > 0 {
				bd := s.BitsPerSample
				meta.BitDepth = &bd
			} else if bd, err := strconv.Atoi(s.BitsPerRaw); err == nil && bd > 0 {
				meta.BitDepth = &bd
			}
			for k, v := range s.Tags {
				lk := strings.ToLower(k)
				if _, exists := mergedTags[lk]; !exists {
					mergedTags[lk] = strings.TrimSpace(v)
				}
			}
		}
	}

	if !audioFound {
		return domain.ExtractedMetadata{}, fmt.Errorf("no audio stream found in %q", filepath.Base(path))
	}

	meta.Container = primaryContainer(out.Format.FormatName, filepath.Ext(path))
	if dur, err := strconv.ParseFloat(out.Format.Duration, 64); err == nil && dur > 0 {
		meta.DurationMS = int64(dur * 1000)
	}
	if meta.BitrateKBPS == 0 {
		if br, err := strconv.Atoi(out.Format.BitRate); err == nil && br > 0 {
			meta.BitrateKBPS = br / 1000
		}
	}

	// Normalized lookup covering ID3v2, Vorbis, and iTunes/MP4 atoms.
	meta.Title = firstTag(mergedTags, "title", "\xa9nam", "©nam")
	meta.Artist = firstTag(mergedTags, "artist", "\xa9art", "©art")
	meta.AlbumArtist = firstTag(mergedTags, "album_artist", "albumartist", "aart")
	meta.Album = firstTag(mergedTags, "album", "\xa9alb", "©alb")
	meta.Genre = firstTag(mergedTags, "genre", "\xa9gen", "©gen")
	meta.Composer = firstTag(mergedTags, "composer", "\xa9wrt", "©wrt")

	if meta.Title == "" {
		base := filepath.Base(path)
		meta.Title = strings.TrimSuffix(base, filepath.Ext(base))
	}
	if meta.Artist == "" && meta.AlbumArtist != "" {
		meta.Artist = meta.AlbumArtist
	}
	if meta.AlbumArtist == "" && meta.Artist != "" {
		meta.AlbumArtist = meta.Artist
	}

	meta.Year = parseYear(firstTag(mergedTags, "date", "year", "tyer", "\xa9day", "©day"))
	meta.TrackNumber = parseIndex(firstTag(mergedTags, "track", "trkn"))
	meta.DiscNumber = parseIndex(firstTag(mergedTags, "disc", "disk", "tpos"))
	if meta.DiscNumber == 0 {
		meta.DiscNumber = 1
	}

	rawJSON, _ := json.Marshal(mergedTags)
	meta.RawTagsJSON = string(rawJSON)
	return meta, nil
}

func (e *Extractor) ExtractCoverArt(ctx context.Context, path string) ([]byte, string, error) {
	cmd := exec.CommandContext(ctx, e.FFmpegPath,
		"-v", "error",
		"-i", path,
		"-an",
		"-vcodec", "copy",
		"-f", "image2pipe",
		"-",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, "", fmt.Errorf("ffmpeg cover art: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	data := stdout.Bytes()
	if len(data) == 0 {
		return nil, "", domain.ErrNotFound
	}
	mime := http.DetectContentType(data)
	return data, mime, nil
}

func primaryContainer(formatName, ext string) string {
	if formatName != "" {
		parts := strings.Split(formatName, ",")
		if parts[0] != "" {
			return strings.ToLower(strings.TrimSpace(parts[0]))
		}
	}
	return strings.TrimPrefix(strings.ToLower(ext), ".")
}

func firstTag(tags map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(tags[k]); v != "" {
			return v
		}
	}
	return ""
}

func parseIndex(raw string) int {
	if raw == "" {
		return 0
	}
	if slash := strings.IndexByte(raw, '/'); slash >= 0 {
		raw = raw[:slash]
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func parseYear(raw string) int {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 4 {
		if y, err := strconv.Atoi(raw[:4]); err == nil && y >= 1000 && y <= 9999 {
			return y
		}
	}
	return 0
}
