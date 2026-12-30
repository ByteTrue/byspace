package server

import (
	"bytes"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func (f *sessionScopeFixture) downloadURL(t *testing.T, name string) string {
	t.Helper()
	return f.downloadFrom(t, f.dirA, name)
}

func (f *sessionScopeFixture) downloadFrom(t *testing.T, cwd, name string) string {
	t.Helper()
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "file.download_token.request", "requestId": "download", "cwd": cwd, "path": name,
	})
	resp := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "file.download_token.response", "download")
	token, _ := resp["token"].(string)
	if token == "" || resp["fileName"] != filepath.Base(name) {
		t.Fatalf("download issue failed: %v", resp["error"])
	}
	return "http" + strings.TrimSuffix(strings.TrimPrefix(f.wsURL, "ws"), "/ws") + "/api/files/download?token=" + token
}

func requireDownloadDenied(t *testing.T, url string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal("download request failed")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 403 || strings.Contains(string(body), "private") {
		t.Fatalf("expected denial without file bytes, status %d", resp.StatusCode)
	}
}

func TestScopedDownloadScopeChange(t *testing.T) {
	f := newSessionScopeFixture(t)
	if err := os.WriteFile(filepath.Join(f.dirA, "entry"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	url := f.downloadURL(t, "entry")
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "switch",
		"sessionId": f.sessionIDForOtherConnection(t), "scope": map[string]any{"pathPrefixes": []string{f.dirB}},
	})
	if readUntilSessionType(t, f.ctx, f.ownerWS, "access.session.set_scope.response", "")["updated"] != true {
		t.Fatal("scope unchanged")
	}
	requireDownloadDenied(t, url)
}

func TestScopedDownloadSubstitution(t *testing.T) {
	f := newSessionScopeFixture(t)
	file := filepath.Join(f.dirA, "entry")
	if err := os.WriteFile(file, []byte("initial"), 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1700000000, 0)
	if err := os.Chtimes(file, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	url := f.downloadURL(t, "entry")
	if err := os.Rename(file, file+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	requireDownloadDenied(t, url)
}

func TestScopedDownloadSingleUseAndRetry(t *testing.T) {
	f := newSessionScopeFixture(t)
	const name = " 雪.bin"
	data := bytes.Repeat([]byte{0, 255, 128, 1}, 1<<20)
	file := filepath.Join(f.dirA, name)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	url := f.downloadURL(t, name)
	requireDownloadDenied(t, url+"%20")
	requireDownloadDenied(t, url+"&token=invalid")
	results := make(chan int, 2)
	for range 2 {
		go func() {
			resp, err := http.Get(url)
			if err != nil {
				results <- 0
				return
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				results <- 0
				return
			}
			switch resp.StatusCode {
			case http.StatusOK:
				kind, params, _ := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
				if kind != "attachment" || params["filename"] != name || resp.ContentLength != int64(len(data)) ||
					resp.Header.Get("Content-Type") != "application/octet-stream" || !bytes.Equal(body, data) {
					t.Error("unexpected download metadata or binary content")
				}
			case http.StatusForbidden:
				if bytes.Contains(body, data[:4]) {
					t.Error("rejected download returned file bytes")
				}
			}
			results <- resp.StatusCode
		}()
	}
	got := []int{<-results, <-results}
	slices.Sort(got)
	if !slices.Equal(got, []int{200, 403}) {
		t.Fatalf("concurrent download statuses %v", got)
	}
	requireDownloadDenied(t, url)
	if err := os.Truncate(file, 0); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(f.downloadURL(t, name))
	if err != nil {
		t.Fatal("retry failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength != 0 {
		t.Fatalf("empty retry: %d size %d", resp.StatusCode, resp.ContentLength)
	}
}

func TestScopedDownloadEvictedDuringDelivery(t *testing.T) {
	f := newSessionScopeFixture(t)
	file := filepath.Join(f.dirA, "entry")
	if err := os.WriteFile(file, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(file, 32<<20); err != nil {
		t.Fatal(err)
	}
	unused := f.downloadURL(t, "entry")
	resp, err := http.Get(f.downloadURL(t, "entry"))
	if err != nil {
		t.Fatal("delivery failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength != 32<<20 {
		t.Fatal("expected large download")
	}
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{"type": "access.session.evict.request", "requestId": "evict", "sessionId": f.sessionIDForOtherConnection(t)})
	if readUntilSessionType(t, f.ctx, f.ownerWS, "access.session.evict.response", "")["evicted"] != float64(1) {
		t.Fatal("session not evicted")
	}
	requireDownloadDenied(t, unused)
	n, err := io.Copy(io.Discard, resp.Body)
	if err == nil || n >= resp.ContentLength {
		t.Fatal("delivery continued after eviction")
	}
}
