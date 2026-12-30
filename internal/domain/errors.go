package domain

import "errors"

// Sentinel errors shared across domain, port, application, and API layers.
var (
	ErrNotFound          = errors.New("not found")
	ErrConflict          = errors.New("conflict")
	ErrValidation        = errors.New("validation error")
	ErrUnauthorized      = errors.New("unauthorized")
	ErrForbidden         = errors.New("forbidden")
	ErrUnavailable       = errors.New("storage unavailable")
	ErrAuthExpired       = errors.New("storage authentication expired")
	ErrRateLimited       = errors.New("rate limited")
	ErrPermissionDenied  = errors.New("permission denied")
	ErrRangeNotSupported = errors.New("range requests not supported")
	ErrInvalidRange      = errors.New("invalid byte range")
)
