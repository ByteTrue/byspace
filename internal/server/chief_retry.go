package server

import (
	"context"
	"errors"
	"regexp"
	"time"
)

// defaultChiefTransientRetryDelays are the waits between retries of a background Chief turn that
// failed with a transient provider error. Two retries cover a brief upstream blip without delaying
// a user-facing command for long.
var defaultChiefTransientRetryDelays = []time.Duration{time.Second, 2 * time.Second}

const (
	archiveRetryBaseDelay = time.Minute
	archiveRetryMaxDelay  = 5 * time.Minute
)

// isTransientProviderError reports whether an error looks like a temporary provider/network
// failure worth retrying. Cancellation and deadlines are not retried: the caller's context is
// already done. Ordinary failures (bad response shape, archiver refused to answer) fail once.
func isTransientProviderError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return transientProviderErrorPattern.MatchString(err.Error())
}

// transientProviderErrorPattern matches status codes and network wording as tokens, so an ID or
// path containing "502" or "eof" does not turn an ordinary failure into a retry.
var transientProviderErrorPattern = regexp.MustCompile(
	`(?i:(?:^|[\s:(])eof(?:$|[\s).,;:])|unexpected eof|` +
		`\b(?:502|503|504|429)\b|` +
		`bad gateway|service unavailable|gateway timeout|` +
		`connection reset|connection refused|connection closed|` +
		`\btimeout\b|timed out|temporarily unavailable|temporary failure|` +
		`\boverloaded\b|\btry again\b|rate limit)`,
)

func (b *chiefBridge) waitTransientRetry(ctx context.Context, delay time.Duration) error {
	if b != nil && b.retryWait != nil {
		return b.retryWait(ctx, delay)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// runWithTransientRetry runs fn and retries only transient provider failures with the bridge's
// bounded backoff. A cancellation during the wait stops immediately and is returned as the error.
func (b *chiefBridge) runWithTransientRetry(
	ctx context.Context,
	run func(context.Context) (string, error),
) (string, error) {
	delays := defaultChiefTransientRetryDelays
	if b != nil && b.transientRetryDelays != nil {
		delays = b.transientRetryDelays
	}
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		out, err := run(ctx)
		if err == nil {
			return out, nil
		}
		if !isTransientProviderError(err) || attempt >= len(delays) {
			return "", err
		}
		if waitErr := b.waitTransientRetry(ctx, delays[attempt]); waitErr != nil {
			return "", waitErr
		}
	}
}

// archiveRetryPending reports whether a failed idle archive still has a retry scheduled in the
// future.
func (b *chiefBridge) archiveRetryPending(agentID string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	at, ok := b.archiveRetryAt[agentID]
	return ok && now.Before(at)
}

// scheduleArchiveRetry records the next bounded retry for an idle archive that failed transiently.
// The first retry waits one minute; each consecutive failure doubles the wait to a five-minute cap.
func (b *chiefBridge) scheduleArchiveRetry(agentID string, now time.Time) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.archiveRetryAt == nil {
		b.archiveRetryAt = make(map[string]time.Time)
	}
	if b.archiveRetryDelay == nil {
		b.archiveRetryDelay = make(map[string]time.Duration)
	}
	delay := archiveRetryBaseDelay
	if previous := b.archiveRetryDelay[agentID]; previous > 0 {
		delay = previous * 2
		if delay > archiveRetryMaxDelay {
			delay = archiveRetryMaxDelay
		}
	}
	b.archiveRetryDelay[agentID] = delay
	b.archiveRetryAt[agentID] = now.Add(delay)
	return delay
}
