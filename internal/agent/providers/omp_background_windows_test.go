//go:build windows

package providers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"golang.org/x/sys/windows"
)

func holdOMPResponseForWriteOnly(t *testing.T, path string) windows.Handle {
	t.Helper()
	handle, err := windows.CreateFile(
		windows.StringToUTF16Ptr(path),
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_WRITE,
		nil,
		windows.CREATE_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		t.Fatal(err)
	}
	return handle
}

func requireOMPResponseSharingViolation(t *testing.T, path string) {
	t.Helper()
	file, err := os.Open(path)
	if err == nil {
		_ = file.Close()
		t.Fatalf("sharing lock did not deny reading %s", path)
	}
	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("read under sharing lock = %v, want %v", err, windows.ERROR_SHARING_VIOLATION)
	}
}

func TestNativeJobsOMPTransientSharingConflictConfirmsWithoutResentStop(t *testing.T) {
	s, log := startOMPControlledJobPeer(t, ompBackgroundFixtureConfig{mode: "accepted", direct: true})
	requireOMPFixtureJob(t, s)
	responsePath := filepath.Join(s.backgroundControlDir, "control-response.json")
	lock := holdOMPResponseForWriteOnly(t, responsePath)
	released := false
	release := func() {
		if !released {
			released = true
			_ = windows.CloseHandle(lock)
		}
	}
	defer release()
	requireOMPResponseSharingViolation(t, responsePath)
	poll := make(chan time.Time)
	type stopResult struct {
		tasks []sdk.BackgroundTask
		err   error
	}
	done := make(chan stopResult, 1)
	go func() {
		tasks, err := s.stopOMPBackgroundJobWithPoll(t.Context(), "job-1", poll)
		done <- stopResult{tasks: tasks, err: err}
	}()
	select {
	case poll <- time.Now():
	case result := <-done:
		t.Fatalf("stop settled before transient retry: %+v %v", result.tasks, result.err)
	case <-time.After(3 * time.Second):
		t.Fatal("stop did not reach retry wait")
	}
	awaitOMPFixtureEvent(t, log, "responseWritten")
	awaitOMPRosterLen(t, s, 0)
	release()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	confirmed := false
	for !confirmed {
		select {
		case poll <- time.Now():
		case result := <-done:
			if result.err != nil || len(result.tasks) != 0 {
				t.Fatalf("confirmed stop = %+v %v", result.tasks, result.err)
			}
			confirmed = true
		case <-deadline.C:
			t.Fatal("stop did not confirm after sharing lock release")
		}
	}
	if requests := ompFixtureEventCount(t, log, "request"); requests != 1 {
		t.Fatalf("stop request count = %d, want 1", requests)
	}
	if cancels := ompFixtureEventCount(t, log, "nativeCancel"); cancels != 1 {
		t.Fatalf("native cancel count = %d, want 1", cancels)
	}
	if _, err := os.Stat(filepath.Join(s.backgroundControlDir, "control-request.json")); !os.IsNotExist(err) {
		t.Fatalf("confirmed stop left control request: %v", err)
	}
}

func TestNativeJobsOMPStopConfirmationStopsOnContextCancel(t *testing.T) {
	s, log := startOMPControlledJobPeer(t, ompBackgroundFixtureConfig{mode: "accepted", direct: true})
	requireOMPFixtureJob(t, s)
	responsePath := filepath.Join(s.backgroundControlDir, "control-response.json")
	lock := holdOMPResponseForWriteOnly(t, responsePath)
	defer windows.CloseHandle(lock)
	requireOMPResponseSharingViolation(t, responsePath)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	poll := make(chan time.Time)
	done := make(chan error, 1)
	go func() {
		_, err := s.stopOMPBackgroundJobWithPoll(ctx, "job-1", poll)
		done <- err
	}()
	select {
	case poll <- time.Now():
	case err := <-done:
		t.Fatalf("stop settled before transient retry: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("stop did not reach retry wait")
	}
	awaitOMPFixtureEvent(t, log, "responseWritten")
	awaitOMPRosterLen(t, s, 0)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || err.Error() != "OMP background-job stop confirmation: context canceled" {
			t.Fatalf("cancelled confirmation = %v, want context cancellation", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stop did not stop on context cancellation")
	}
	if requests := ompFixtureEventCount(t, log, "request"); requests != 1 {
		t.Fatalf("stop request count = %d, want 1", requests)
	}
	if cancels := ompFixtureEventCount(t, log, "nativeCancel"); cancels != 1 {
		t.Fatalf("native cancel count = %d, want 1", cancels)
	}
	if _, err := os.Stat(filepath.Join(s.backgroundControlDir, "control-request.json")); !os.IsNotExist(err) {
		t.Fatalf("cancelled stop left control request: %v", err)
	}
}

func TestNativeJobsOMPStopRetriesTransientSharingConflictUntilDeadline(t *testing.T) {
	s, _ := startOMPControlledJobPeer(t, ompBackgroundFixtureConfig{mode: "accepted", direct: true})
	requireOMPFixtureJob(t, s)
	responsePath := filepath.Join(s.backgroundControlDir, "control-response.json")
	lock := holdOMPResponseForWriteOnly(t, responsePath)
	defer windows.CloseHandle(lock)
	requireOMPResponseSharingViolation(t, responsePath)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	_, err := s.ManageBackgroundTerminal(ctx, "job-1")
	if !errors.Is(err, context.DeadlineExceeded) || err.Error() != "OMP background-job stop confirmation: context deadline exceeded" {
		t.Fatalf("stop under sharing lock = %v, want confirmation deadline", err)
	}
	if _, err := os.Stat(filepath.Join(s.backgroundControlDir, "control-request.json")); !os.IsNotExist(err) {
		t.Fatalf("deadline stop left control request: %v", err)
	}
}

func TestOMPTransientResponseReadErrorClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "other", err: errors.New("read failed"), want: false},
		{name: "access denied", err: windows.ERROR_ACCESS_DENIED, want: false},
		{name: "file missing", err: windows.ERROR_FILE_NOT_FOUND, want: false},
		{name: "sharing violation", err: windows.ERROR_SHARING_VIOLATION, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ompTransientResponseReadError(tc.err); got != tc.want {
				t.Fatalf("transient(%v) = %t, want %t", tc.err, got, tc.want)
			}
		})
	}
}
