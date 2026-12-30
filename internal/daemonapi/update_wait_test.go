package daemonapi

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestWaitForUpdateOnlyRenewsOnProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, report, stop := WaitForUpdate(context.Background(), nil)
		defer stop()
		for n := int64(1); n <= 130; n++ {
			time.Sleep(5 * time.Second)
			report(UpdateProgress{Phase: UpdatePhaseDownloading, DownloadedBytes: n})
		}
		if ctx.Err() != nil {
			t.Fatal("active transfer expired")
		}
		for i := 0; i < 10; i++ {
			time.Sleep(time.Minute)
			report(UpdateProgress{Phase: UpdatePhaseDownloading, DownloadedBytes: 130})
		}
		synctest.Wait()
		if context.Cause(ctx) != context.DeadlineExceeded {
			t.Fatal("duplicate reports masked silence")
		}
	})
}
