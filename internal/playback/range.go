package playback

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

// ParseSingleRange parses an RFC 9110 single HTTP byte Range header for an object of total size.
// Returns (nil, nil) when header is empty. Returns domain.ErrInvalidRange for unsatisfiable or multi-range headers.
func ParseSingleRange(header string, totalSize int64) (*port.ByteRange, error) {
	header = strings.TrimSpace(header)
	if header == "" {
		return nil, nil
	}
	if !strings.HasPrefix(header, "bytes=") {
		return nil, fmt.Errorf("%w: unsupported range unit", domain.ErrInvalidRange)
	}
	spec := strings.TrimSpace(strings.TrimPrefix(header, "bytes="))
	if spec == "" || strings.Contains(spec, ",") {
		return nil, fmt.Errorf("%w: single range required", domain.ErrInvalidRange)
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 || totalSize <= 0 {
		return nil, domain.ErrInvalidRange
	}

	startStr := strings.TrimSpace(parts[0])
	endStr := strings.TrimSpace(parts[1])

	// Suffix range: bytes=-N
	if startStr == "" {
		n, err := strconv.ParseInt(endStr, 10, 64)
		if err != nil || n <= 0 {
			return nil, domain.ErrInvalidRange
		}
		if n >= totalSize {
			return &port.ByteRange{Start: 0, End: totalSize - 1}, nil
		}
		return &port.ByteRange{Start: totalSize - n, End: totalSize - 1}, nil
	}

	start, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil || start < 0 || start >= totalSize {
		return nil, domain.ErrInvalidRange
	}

	// Open-ended range: bytes=N-
	if endStr == "" {
		return &port.ByteRange{Start: start, End: totalSize - 1}, nil
	}

	end, err := strconv.ParseInt(endStr, 10, 64)
	if err != nil || end < start {
		return nil, domain.ErrInvalidRange
	}
	if end >= totalSize {
		end = totalSize - 1
	}
	return &port.ByteRange{Start: start, End: end}, nil
}
