package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Reading a file to compute its revision once a second is affordable for a source file and
// ruinous for a 10 MB log; the stamp is a stat, and only a change in it is worth a read.
func TestFileSubscriptionUsesStampToSkipReads(t *testing.T) {
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: writeFaithfulFakePi(t)}))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	file := filepath.Join(tmp, "watched.txt")
	if err := os.WriteFile(file, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}

	sink := &recordingSink{}
	srv.mu.Lock()
	srv.connections[sink] = true
	srv.fileSubs[fileRequestKey{sink, "sub1"}] = &fileSubscription{
		id: "sub1", sink: sink, cwd: tmp, path: "watched.txt",
	}
	srv.mu.Unlock()

	// First poll records the stamp; the version starts empty so this one pushes.
	srv.PollSubscriptionsOnce(context.Background())
	srv.mu.Lock()
	afterFirst := srv.fileSubs[fileRequestKey{sink, "sub1"}]
	srv.mu.Unlock()
	if afterFirst.stamp == nil {
		t.Fatal("the stamp was not recorded")
	}
	firstCount := sink.count()

	// No change: no push and the stamp is unchanged.
	srv.PollSubscriptionsOnce(context.Background())
	if sink.count() != firstCount {
		t.Fatal("an unchanged file must not push")
	}

	// A real change pushes, and the stamp moves.
	if err := os.WriteFile(file, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Force a distinct mtime: filesystems with coarse timestamps could otherwise hide it.
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(file, future, future)

	srv.PollSubscriptionsOnce(context.Background())
	if sink.count() <= firstCount {
		t.Fatal("a changed file must push")
	}
	srv.mu.Lock()
	afterChange := srv.fileSubs[fileRequestKey{sink, "sub1"}]
	srv.mu.Unlock()
	if afterChange.stamp == afterFirst.stamp {
		t.Fatal("the stamp should have moved")
	}
}

// recordingSink counts the messages a subscription pushed.
type recordingSink struct {
	mu           sync.Mutex
	texts        []string
	binaries     int
	binaryFrames [][]byte
	onBinary     func([]byte)
	onText       func(string)
}

func (r *recordingSink) SendText(_ context.Context, text string) error {
	r.mu.Lock()
	r.texts = append(r.texts, text)
	onText := r.onText
	r.mu.Unlock()
	if onText != nil {
		onText(text)
	}
	return nil
}

func (r *recordingSink) SendBinary(_ context.Context, data []byte) error {
	r.mu.Lock()
	r.binaries++
	r.binaryFrames = append(r.binaryFrames, append([]byte(nil), data...))
	onBinary := r.onBinary
	r.mu.Unlock()
	if onBinary != nil {
		onBinary(data)
	}
	return nil
}

func (r *recordingSink) Close(websocket.StatusCode, string) error { return nil }

func (r *recordingSink) binarySnapshot() [][]byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([][]byte(nil), r.binaryFrames...)
}

func (r *recordingSink) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.texts)
}

func TestFileSubscriptionReplacementAndRestore(t *testing.T) {
	dir := t.TempDir()
	srv := newIsolatedTestServer(t, t.TempDir())
	a, b := &recordingSink{}, &recordingSink{}
	file := filepath.Join(dir, "item")
	stamp := time.Now().Truncate(time.Second)
	replace := func(body string) {
		tmp := file + ".tmp"
		if err := os.WriteFile(tmp, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(tmp, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, file); err != nil {
			t.Fatal(err)
		}
	}
	replace("one")
	ctx := t.Context()
	for _, sink := range []*recordingSink{a, b} {
		srv.mu.Lock()
		srv.connections[sink] = true
		srv.mu.Unlock()
		srv.handleFileSubscribe(ctx, sink, []byte(fmt.Sprintf(`{"subscriptionId":"same","cwd":%q,"path":"item"}`, dir)))
	}
	updates := func(sink *recordingSink) string {
		t.Helper()
		sink.mu.Lock()
		defer sink.mu.Unlock()
		var seen []string
		for _, raw := range sink.texts {
			var env struct {
				Message struct {
					Type    string
					Payload struct {
						Version struct {
							Status string
							Path   string
						}
					}
				}
			}
			if err := json.Unmarshal([]byte(raw), &env); err != nil {
				t.Fatal(err)
			}
			if env.Message.Type == "fs.file.update" {
				v := env.Message.Payload.Version
				seen = append(seen, v.Path+"/"+v.Status)
			}
		}
		return strings.Join(seen, ",")
	}
	check := func(wantA, wantB string) {
		t.Helper()
		srv.PollSubscriptionsOnce(ctx)
		if gotA, gotB := updates(a), updates(b); gotA != wantA || gotB != wantB {
			t.Fatalf("received %q,%q want %q,%q", gotA, gotB, wantA, wantB)
		}
	}
	const ready = "item/ready"
	const gone = ready + ",item/missing"
	const restored = gone + "," + ready
	replace("two")
	check(ready, ready)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	check(gone, gone)
	check(gone, gone)
	replace("two")
	check(restored, restored)
	srv.handleFileUnsubscribe(ctx, a, []byte(`{"subscriptionId":"same"}`))
	replace("new")
	check(restored, restored+","+ready)
	srv.mu.Lock()
	stale := srv.fileSubs[fileRequestKey{b, "same"}]
	srv.mu.Unlock()
	srv.handleFileSubscribe(ctx, b, []byte(fmt.Sprintf(`{"subscriptionId":"same","cwd":%q,"path":"other"}`, dir)))
	replace("old")
	srv.pollFile(ctx, stale)
	check(restored, restored+","+ready)
}
