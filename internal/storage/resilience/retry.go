package resilience

import (
	"context"
	"errors"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
)

// Do retries idempotent storage calls on transient ErrUnavailable / ErrRateLimited errors.
func Do(ctx context.Context, maxAttempts int, baseDelay time.Duration, fn func() error) error {
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	if baseDelay <= 0 {
		baseDelay = 50 * time.Millisecond
	}

	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		err = fn()
		if err == nil {
			return nil
		}
		if !errors.Is(err, domain.ErrUnavailable) && !errors.Is(err, domain.ErrRateLimited) {
			return err
		}
		if attempt == maxAttempts-1 {
			break
		}
		delay := baseDelay << attempt
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return err
}
