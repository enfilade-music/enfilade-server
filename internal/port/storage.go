package port

import (
	"context"
	"io"
	"time"
)

// Capabilities declares what a storage provider reliably supports.
type Capabilities struct {
	RangeReads     bool
	RandomAccess   bool
	ChangeCursor   bool
	ContentHashes  bool
	ConsistentStat bool
	Writable       bool
	MaxConcurrency int
}

// ByteRange represents an inclusive byte interval [Start, End].
// End == -1 means "read to EOF".
type ByteRange struct {
	Start int64
	End   int64
}

// ObjectMeta is provider-agnostic metadata for a stored object.
type ObjectMeta struct {
	Key         string
	Size        int64
	ModTime     time.Time
	ETag        string
	ContentHash string
	ContentType string
	IsDir       bool
	Extra       map[string]string
}

// ListOptions controls paginated object listing.
type ListOptions struct {
	Prefix    string
	Recursive bool
	Cursor    string
	Limit     int
}

// ListResult holds one page of listed objects.
type ListResult struct {
	Objects    []ObjectMeta
	NextCursor string
	ChangeMark string
	Complete   bool
}

// StreamHandle wraps an opened audio stream with resolved metadata.
type StreamHandle struct {
	Body        io.ReadCloser
	Size        int64
	RangeStart  int64
	RangeEnd    int64
	ContentType string
	ETag        string
	Partial     bool
}

// StorageProvider is the mandatory read-only contract for all storage backends.
type StorageProvider interface {
	Type() string
	Capabilities() Capabilities
	HealthCheck(ctx context.Context) error
	List(ctx context.Context, opts ListOptions) (ListResult, error)
	Stat(ctx context.Context, key string) (ObjectMeta, error)
	Open(ctx context.Context, key string, rng *ByteRange) (StreamHandle, error)
	Close() error
}

// ReadinessChecker checks whether a subsystem is ready to serve traffic.
type ReadinessChecker interface {
	Ready(ctx context.Context) error
}
