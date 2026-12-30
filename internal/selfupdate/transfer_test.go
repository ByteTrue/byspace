package selfupdate

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestTransferRecovery(t *testing.T) {
	for _, mode := range []string{"resume", "ignored", "bad-range", "short", "mismatch", "startup", "headers-only", "cancel-read", "cancel-backoff"} {
		t.Run(mode, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "stage")
			previous := http.DefaultTransport
			defer func() { http.DefaultTransport = previous }()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(WithProxy(context.Background(), "direct"))
				defer cancel()
				requests := make(chan string, 10)
				http.DefaultTransport = &http.Transport{DisableKeepAlives: true, DialContext: func(context.Context, string, string) (net.Conn, error) {
					c, p := net.Pipe()
					go func() {
						defer p.Close()
						req, err := http.ReadRequest(bufio.NewReader(p))
						if err != nil {
							return
						}
						requests <- req.Header.Get("Range")
						if mode == "headers-only" {
							time.Sleep(20 * time.Second)
							fmt.Fprint(p, "HTTP/1.1 200 OK\r\nContent-Length: 6\r\n\r\n")
						}
						if mode == "startup" || mode == "headers-only" {
							var b [1]byte
							p.Read(b[:])
							return
						}
						if mode == "short" {
							fmt.Fprint(p, "HTTP/1.1 200 OK\r\nContent-Length: 3\r\n\r\nabc")
							return
						}
						if len(requests) == 1 {
							fmt.Fprint(p, "HTTP/1.1 200 OK\r\nContent-Length: 6\r\n\r\nabc")
							if mode != "cancel-backoff" {
								var b [1]byte
								p.Read(b[:])
							}
							return
						}
						if mode == "ignored" {
							fmt.Fprint(p, "HTTP/1.1 200 OK\r\nContent-Length: 6\r\n\r\nabcdef")
							return
						}
						end := 5
						if mode == "bad-range" {
							end = 4
						}
						tail := "def"
						if mode == "mismatch" {
							tail = "deg"
						}
						fmt.Fprintf(p, "HTTP/1.1 206 Partial Content\r\nContent-Range: bytes 3-%d/6\r\nContent-Length: 3\r\n\r\n%s", end, tail)
					}()
					return c, nil
				}}
				if mode == "cancel-read" || mode == "cancel-backoff" {
					time.AfterFunc(time.Second, cancel)
				}
				start := time.Now()
				asset := Asset{URL: "http://peer.invalid/asset", Size: 6, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("abcdef")))}
				if mode == "short" {
					asset.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte("abc")))
				}
				err := DownloadAsset(ctx, asset, dest)
				elapsed := time.Since(start)
				t.Logf("elapsed=%s requests=%d err=%v", elapsed, len(requests), err)
				got, readErr := os.ReadFile(dest)
				if mode == "resume" || mode == "ignored" {
					if err != nil || string(got) != "abcdef" || elapsed != 32*time.Second || len(requests) != 2 || <-requests != "" || <-requests != "bytes=3-" {
						t.Fatal("expected range recovery after one idle timeout and backoff")
					}
					return
				}
				if err == nil || !errors.Is(readErr, os.ErrNotExist) {
					t.Fatal("failed transfer left a candidate")
				}
				if (mode == "startup" || mode == "headers-only") && (elapsed != 4*time.Minute || len(requests) != 6) {
					t.Fatal("unexpected retry budget")
				}
				if ctx.Err() != nil && (!errors.Is(err, context.Canceled) || elapsed != time.Second || len(requests) != 1) {
					t.Fatal("cancellation lost")
				}
			})
		})
	}
}
