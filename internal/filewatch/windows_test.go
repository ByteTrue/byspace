//go:build windows

package filewatch

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsFirstReadIsIndependentOfSubscribingThread(t *testing.T) {
	root := t.TempDir()
	obs := newWindowsObservation()
	defer obs.Close()
	events := make(chan Event, 1)
	created := filepath.Join(root, "created")

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	sub, err := obs.Subscribe(root, Options{}, func(ev Event) {
		if ev.Path == created && ev.Kind == Created {
			events <- ev
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	// CancelIo only cancels reads issued by the calling thread. The watcher's
	// first read must survive cancellation on the subscribing thread.
	watch := sub.(*windowsSubscription)
	if err := windows.CancelIo(watch.handle); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(created, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-events:
	case <-watch.done:
		t.Fatal("cancelling I/O on the subscribing thread stopped the watcher")
	case <-time.After(conformanceTimeout):
		t.Fatal("no create event after cancelling I/O on the subscribing thread")
	}
}

func TestWindowsReleaseWhileSubscriberIsBlockedInRead(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	// Reuse the subscribing thread for a synchronous pipe read, as can happen
	// when the daemon starts reading an agent's output after subscribing.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	obs := newWindowsObservation()
	defer obs.Close()
	sub, err := obs.Subscribe(t.TempDir(), Options{}, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}

	// On failure unblock the reader so teardown can still finish.
	timer := time.AfterFunc(conformanceTimeout, func() { w.Close() })
	done := make(chan struct{})
	go func() {
		defer close(done)
		sub.Release()
		w.Close()
	}()
	var buf [1]byte
	_, err = r.Read(buf[:])
	<-done
	if !timer.Stop() {
		t.Fatal("Release waited for the subscriber's unrelated pipe read")
	}
	if err != io.EOF {
		t.Fatalf("pipe read: got %v, want EOF", err)
	}
}
