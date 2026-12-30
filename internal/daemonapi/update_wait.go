package daemonapi

import (
	"context"
	"time"
)

// WaitForUpdate bounds silence on a dedicated update connection. Leave room
// for all six asset attempts and backoffs, even before the first byte.
// The daemon owns the shorter transfer timer and any retries.
func WaitForUpdate(parent context.Context, render func(UpdateProgress)) (context.Context, func(UpdateProgress), context.CancelFunc) {
	const silence = 10 * time.Minute
	ctx, cancel := context.WithCancelCause(parent)
	timer := time.AfterFunc(silence, func() { cancel(context.DeadlineExceeded) })
	var last int64
	report := func(p UpdateProgress) {
		if p.DownloadedBytes > last {
			timer.Reset(silence)
		}
		last = p.DownloadedBytes
		if render != nil {
			render(p)
		}
	}
	return ctx, report, func() { timer.Stop(); cancel(nil) }
}
