//go:build unix

package providers_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"golang.org/x/sys/unix"
)

func TestExternalUsageFIFORejectsBeforeWaitingForWriter(t *testing.T) {
	for _, alreadyCanceled := range []bool{false, true} {
		t.Run(map[bool]string{false: "live", true: "canceled"}[alreadyCanceled], func(t *testing.T) {
			c := usageIntegration(t)
			c.CredentialFile = filepath.Join(t.TempDir(), "owned-fifo")
			if err := unix.Mkfifo(c.CredentialFile, 0600); err != nil {
				t.Fatal(err)
			}
			info, err := os.Lstat(c.CredentialFile)
			if err != nil || !filepath.IsAbs(c.CredentialFile) || info.Mode()&os.ModeNamedPipe == 0 {
				t.Fatal("FIFO fixture was not established")
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if alreadyCanceled {
				cancel()
			}
			transport := &usageTransport{t: t}
			done := make(chan error, 1)
			go func() { _, err := providers.NewExternalUsageReader(transport).Read(ctx, c); done <- err }()
			// An already canceled call still gets a bounded scheduling window in which
			// to return; the deadline below also bounds regression cleanup for live calls.
			select {
			case err := <-done:
				if err == nil || transport.calls != 0 {
					t.Fatal("FIFO was read or dispatched")
				}
				if alreadyCanceled && !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled FIFO read = %v", err)
				}
			case <-time.After(time.Second):
				// Release an implementation regressed to blocking open, then join it. No
				// background reader or FIFO writer is left behind after the failed test.
				keeper, err := unix.Open(c.CredentialFile, unix.O_RDWR|unix.O_NONBLOCK, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer unix.Close(keeper)
				<-done
				t.Fatal("key read waited for a FIFO writer")
			}
		})
	}
}

func TestExternalUsageLocalSymlinkReadsVerifiedRegularTarget(t *testing.T) {
	c := usageIntegration(t)
	target := c.CredentialFile
	c.CredentialFile = filepath.Join(t.TempDir(), "local-key-link")
	if err := os.Symlink(target, c.CredentialFile); err != nil {
		t.Fatal(err)
	}
	transport := &usageTransport{t: t, status: 200, endpoint: "https://openrouter.ai/api/v1/key", body: `{"data":{"usage_daily":0,"usage_weekly":0,"usage_monthly":0}}`}
	report, err := providers.NewExternalUsageReader(transport).Read(t.Context(), c)
	if err != nil || report.Status != "available" || transport.calls != 1 {
		t.Fatalf("local regular target rejected: %v", err)
	}
}
