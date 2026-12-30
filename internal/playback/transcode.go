package playback

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

// FFmpegTranscoder streams on-the-fly transcodes with bounded concurrency and
// immediate cancellation when the caller's context ends.
type FFmpegTranscoder struct {
	FFmpegPath string
	sem        chan struct{}
}

// NewFFmpegTranscoder creates a transcoder allowing at most maxConcurrent active jobs.
func NewFFmpegTranscoder(maxConcurrent int) *FFmpegTranscoder {
	if maxConcurrent <= 0 {
		maxConcurrent = 2
	}
	return &FFmpegTranscoder{
		FFmpegPath: "ffmpeg",
		sem:        make(chan struct{}, maxConcurrent),
	}
}

func (t *FFmpegTranscoder) Start(ctx context.Context, req port.TranscodeRequest) (port.TranscodeStream, error) {
	select {
	case t.sem <- struct{}{}:
	case <-ctx.Done():
		return port.TranscodeStream{}, ctx.Err()
	}

	codec := strings.ToLower(strings.TrimSpace(req.Codec))
	if codec == "" {
		codec = "opus"
	}
	bitrate := req.BitrateKBPS
	if bitrate <= 0 {
		bitrate = 128
	}
	if bitrate > 320 {
		bitrate = 320
	}

	args := []string{"-v", "error"}
	if req.StartMS > 0 {
		args = append(args, "-ss", fmt.Sprintf("%.3f", float64(req.StartMS)/1000.0))
	}
	args = append(args, "-i", req.InputPath, "-vn")

	var contentType string
	switch codec {
	case "opus":
		args = append(args, "-c:a", "libopus", "-b:a", strconv.Itoa(bitrate)+"k", "-f", "ogg", "pipe:1")
		contentType = "audio/ogg"
	case "mp3":
		args = append(args, "-c:a", "libmp3lame", "-b:a", strconv.Itoa(bitrate)+"k", "-f", "mp3", "pipe:1")
		contentType = "audio/mpeg"
	case "aac":
		args = append(args, "-c:a", "aac", "-b:a", strconv.Itoa(bitrate)+"k", "-movflags", "frag_keyframe+empty_moov+faststart", "-f", "mp4", "pipe:1")
		contentType = "audio/mp4"
	case "flac":
		args = append(args, "-c:a", "flac", "-f", "flac", "pipe:1")
		contentType = "audio/flac"
	default:
		<-t.sem
		return port.TranscodeStream{}, fmt.Errorf("%w: unsupported transcode codec %q", domain.ErrValidation, codec)
	}

	cmd := exec.CommandContext(ctx, t.FFmpegPath, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		<-t.sem
		return port.TranscodeStream{}, fmt.Errorf("ffmpeg stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		<-t.sem
		return port.TranscodeStream{}, fmt.Errorf("start ffmpeg: %w", err)
	}

	return port.TranscodeStream{
		Body: &procReadCloser{
			ReadCloser: stdout,
			wait: func() error {
				err := cmd.Wait()
				<-t.sem
				return err
			},
		},
		ContentType: contentType,
	}, nil
}

type procReadCloser struct {
	io.ReadCloser
	wait   func() error
	closed bool
}

func (p *procReadCloser) Close() error {
	if p.closed {
		return nil
	}
	p.closed = true
	cerr := p.ReadCloser.Close()
	_ = p.wait()
	return cerr
}
