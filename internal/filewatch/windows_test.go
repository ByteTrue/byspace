//go:build windows

package filewatch

import (
	"io"
	"os"
	"runtime"
	"testing"
	"time"
)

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
