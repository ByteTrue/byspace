package providers

import (
	"context"
	"encoding/json"
	"time"
)

// MSP admits each command under one UUIDv7. Only explicit intake backpressure
// permits replay; an ambiguous timeout or disconnect must not submit it again.
func museCommand(ctx context.Context, conn museRPC, method string, params map[string]any) (json.RawMessage, error) {
	if _, ok := params["commandId"].(string); !ok {
		params["commandId"] = museCommandID()
	}
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result, err := conn.Request(ctx, method, params)
		if err == nil || !museRetryable(err) || attempt == 2 {
			return result, err
		}
		timer := time.NewTimer(time.Duration(attempt+1) * 100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
