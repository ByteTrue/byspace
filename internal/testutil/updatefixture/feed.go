// Package updatefixture supplies a release over an in-memory HTTP connection.
package updatefixture

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/selfupdate"
)

// Serve installs a local peer for one synctest bubble. Zero chunks leaves the body silent.
func Serve(t *testing.T, assetName string, chunks int) []byte {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	feed, err := json.Marshal(selfupdate.Release{Version: "0.25.0", Assets: map[string]selfupdate.Asset{
		assetName: {URL: "http://peer.invalid/download", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))},
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BYSPACE_UPDATE_FEED", "http://peer.invalid/feed")
	t.Setenv("BYSPACE_PROXY", "direct")
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	http.DefaultTransport = &http.Transport{DisableKeepAlives: true, DialContext: func(context.Context, string, string) (net.Conn, error) {
		c, p := net.Pipe()
		go func() {
			defer p.Close()
			r, err := http.ReadRequest(bufio.NewReader(p))
			if err != nil {
				return
			}
			if r.URL.Path == "/feed" {
				fmt.Fprintf(p, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(feed), feed)
				return
			}
			fmt.Fprintf(p, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n", len(data))
			if chunks == 0 {
				var b [1]byte
				p.Read(b[:])
				return
			}
			for i := 0; i < chunks; i++ {
				time.Sleep(5 * time.Second)
				if _, err := p.Write(data[i*len(data)/chunks : (i+1)*len(data)/chunks]); err != nil {
					return
				}
			}
		}()
		return c, nil
	}}
	return data
}
