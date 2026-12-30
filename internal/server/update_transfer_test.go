package server

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/selfupdate"
	"github.com/ByteTrue/byspace/internal/testutil/updatefixture"
)

func TestScheduledAndDetachedTransfers(t *testing.T) {
	for _, kind := range []string{"scheduled", "detached"} {
		t.Run(kind, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "byspace")
			if err := os.WriteFile(target, []byte("old"), 0755); err != nil {
				t.Fatal(err)
			}
			synctest.Test(t, func(t *testing.T) {
				data := updatefixture.Serve(t, selfupdate.BinaryAsset(), 130)
				s := &Server{version: "0.21.2", bgCtx: context.Background(), updateExecutable: target}
				s.update = NewUpdateCore(s.version, s.updateExecutablePath)
				start := time.Now()
				if kind == "scheduled" {
					s.scheduledUpdateCheck(start, ResolveUpdatePreferences(nil))
				} else {
					ctx, detach := context.WithCancel(s.bgCtx)
					defer detach()
					time.AfterFunc(time.Minute, func() {
						detach()
						state := s.update.Snapshot()
						if state.DownloadedBytes == 0 || state.Phase != UpdatePhaseDownloading {
							t.Error("missing in-flight snapshot")
						}
						if result := s.runDaemonUpdate(s.bgCtx, daemonUpdateAsk{install: true, sink: discardFrameSink{}}); result.Refusal != UpdateRefusalAlreadyUpdating {
							t.Error("concurrent install admitted")
						}
					})
					s.handleDaemonUpdateInstall(ctx, discardFrameSink{}, nil)
				}
				state := s.update.Snapshot()
				got, err := os.ReadFile(target)
				if err != nil || !bytes.Equal(got, data) || !state.PendingRestart || time.Since(start) != 650*time.Second {
					t.Fatalf("elapsed=%s state=%+v read=%v", time.Since(start), state, err)
				}
			})
		})
	}
}
