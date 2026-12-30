package cli

import (
	"bytes"
	"fmt"
	"os"
	"os/signal"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/selfupdate"
	"github.com/ByteTrue/byspace/internal/testutil/updatefixture"
)

func TestUpdateTransferClock(t *testing.T) {
	// Initialize the process-wide signal listener outside the synthetic clock.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	t.Setenv("BYSPACE_HOME", t.TempDir())
	t.Setenv("BYSPACE_PROXY", "direct")
	// Give discovery a single address that fails URL parsing before it can dial.
	// The synthetic clock must not wait on the platform's loopback socket.
	t.Setenv("BYSPACE_HOST", "http://127.0.0.1:invalid")
	for _, chunks := range []int{10, 130, 0} {
		t.Run(fmt.Sprint(chunks), func(t *testing.T) {
			target := installTargetOfThisProcess(t)
			synctest.Test(t, func(t *testing.T) {
				data := updatefixture.Serve(t, selfupdate.BinaryAsset(), chunks)
				var out, stderr bytes.Buffer
				start := time.Now()
				code := Main("0.21.2", []string{"update"}, &out, &stderr)
				elapsed := time.Since(start)
				got, err := os.ReadFile(target)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("elapsed=%s code=%d installed=%t stderr=%s", elapsed, code, bytes.Equal(data, got), stderr.String())
				if chunks == 0 {
					if code == 0 || elapsed != 4*time.Minute || string(got) != "old-binary" {
						t.Fatal("expected six idle attempts, backoff and intact predecessor")
					}
				} else if code != 0 || !bytes.Equal(got, data) || elapsed != time.Duration(chunks)*5*time.Second {
					t.Fatal("progressing install did not complete")
				}
			})
		})
	}
}

// Exercise the same entry point over a real daemon socket and local release feed.
func TestDaemonTransferProgress(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	feed := startUpdateFeed(t, "0.25.0", data)
	daemon := startUpdateDaemon(t, "0.21.2")
	waitForRestartWithin(t, 200*time.Millisecond)
	var out, stderr bytes.Buffer
	code := Main("0.21.2", []string{"update"}, &out, &stderr)
	if code != 0 || feed.lookups.Load() != 1 || !bytes.Contains(out.Bytes(), []byte("downloading")) || !bytes.Contains(out.Bytes(), []byte("waiting for an idle moment")) {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, out.String(), stderr.String())
	}
	got, err := os.ReadFile(daemon.executable)
	if err != nil || !bytes.Equal(data, got) {
		t.Fatalf("wrong installed file: %v", err)
	}
}
