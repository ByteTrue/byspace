package server

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestIsTransientProviderError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"502 bad gateway", errors.New(`gsmagpie: Post "http://localhost:34125/v1/chat/completions": EOF (502: you can retry your request)`), true},
		{"503 unavailable", errors.New("503 Service Unavailable"), true},
		{"504 gateway timeout", errors.New("504 gateway timeout"), true},
		{"429 rate limit", errors.New("429 too many requests, rate limit"), true},
		{"connection reset", errors.New("read tcp: connection reset by peer"), true},
		{"overloaded", errors.New("provider overloaded, try again"), true},
		{"ordinary failure", errors.New("archiver down"), false},
		{"empty checkpoint", errors.New("chief: archiver returned an empty checkpoint"), false},
		{"canceled", context.Canceled, false},
		{"wrapped canceled", fmt.Errorf("turn failed: %w", context.Canceled), false},
		{"deadline", context.DeadlineExceeded, false},
		{"numeric id without status", errors.New("request 1502 failed on port 6502"), false},
		{"path with eof", errors.New("failed to read /tmp/eof.txt"), false},
		{"path with EOF", errors.New("failed to read /tmp/EOF.txt"), false},
		{"lowercase standalone eof", errors.New("stream read eof"), true},
		{"thereof", errors.New("the left half thereof failed"), false},
		{"nil", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isTransientProviderError(tc.err); got != tc.want {
				t.Fatalf("isTransientProviderError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestChiefTransientRetry(t *testing.T) {
	var attempts int
	var waits []time.Duration
	bridge := &chiefBridge{
		transientRetryDelays: []time.Duration{time.Second, 2 * time.Second},
		retryWait: func(ctx context.Context, delay time.Duration) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			waits = append(waits, delay)
			return nil
		},
	}
	out, err := bridge.runWithTransientRetry(context.Background(), func(context.Context) (string, error) {
		attempts++
		if attempts < 3 {
			return "", errors.New("502 bad gateway")
		}
		return "ok", nil
	})
	if err != nil || out != "ok" || attempts != 3 {
		t.Fatalf("transient retry = (%q, %v), attempts=%d, want (ok, nil, 3)", out, err, attempts)
	}
	if len(waits) != 2 || waits[0] != time.Second || waits[1] != 2*time.Second {
		t.Fatalf("retry waits = %v, want [1s 2s]", waits)
	}

	attempts = 0
	_, err = bridge.runWithTransientRetry(context.Background(), func(context.Context) (string, error) {
		attempts++
		return "", errors.New("archiver down")
	})
	if err == nil || attempts != 1 {
		t.Fatalf("non-transient retry error=%v attempts=%d, want immediate failure", err, attempts)
	}

	ctx, cancel := context.WithCancel(context.Background())
	attempts = 0
	bridge.retryWait = func(ctx context.Context, _ time.Duration) error {
		cancel()
		return ctx.Err()
	}
	_, err = bridge.runWithTransientRetry(ctx, func(context.Context) (string, error) {
		attempts++
		return "", errors.New("502 bad gateway")
	})
	if !errors.Is(err, context.Canceled) || attempts != 1 {
		t.Fatalf("canceled retry error=%v attempts=%d, want context.Canceled after one attempt", err, attempts)
	}
}

func TestChiefCompactRetriesTransientArchiveFailure(t *testing.T) {
	bridge, session, msg, platform, _ := newChiefArchiveFixture(t)
	bridge.transientRetryDelays = []time.Duration{time.Second, 2 * time.Second}
	bridge.retryWait = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	var calls int
	bridge.archiveRunner = func(string) (string, error) {
		calls++
		if calls == 1 {
			return "", errors.New("502 Bad Gateway")
		}
		return "[durable] the database is Postgres", nil
	}
	if !bridge.handleTelegramCommand(platform, msg, "/compact") {
		t.Fatal("compact command was not handled")
	}
	if calls != 2 {
		t.Fatalf("archive runner calls = %d, want 2 after transient retry", calls)
	}
	if len(session.compactInstructions) != 1 {
		t.Fatalf("compact instructions = %q, want one after recovered archive", session.compactInstructions)
	}
	entries, err := chief.ReadJournal(bridge.workspaceDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Content != "[durable] the database is Postgres" {
		t.Fatalf("journal = %#v, want recovered checkpoint", entries)
	}
}

func TestIdleChiefArchiveRetriesTransientFailureWithBackoff(t *testing.T) {
	f := newIdleChiefFixture(t)
	// Exercise the sweep's retry schedule directly; the inner archive retry is covered separately.
	f.bridge.transientRetryDelays = []time.Duration{}
	var calls atomic.Int32
	f.bridge.archiveRunner = func(string) (string, error) {
		switch calls.Add(1) {
		case 1, 2:
			return "", errors.New("502 Bad Gateway")
		default:
			return idleChiefCheckpoint, nil
		}
	}
	f.sweep() // first sight records activity at f.now
	f.sweepAfter(15 * time.Minute)
	if got := calls.Load(); got != 1 {
		t.Fatalf("after first idle sweep calls = %d, want 1", got)
	}
	if entries := f.journal(); len(entries) != 0 {
		t.Fatalf("failed archive journalled %#v", entries)
	}
	// First retry backoff is one minute, not another full fifteen-minute window.
	f.sweepAfter(15*time.Minute + 30*time.Second)
	if got := calls.Load(); got != 1 {
		t.Fatalf("before retry due calls = %d, want 1", got)
	}
	f.sweepAfter(16 * time.Minute)
	if got := calls.Load(); got != 2 {
		t.Fatalf("after one-minute retry calls = %d, want 2", got)
	}
	// The second consecutive failure doubles the delay to two minutes.
	f.sweepAfter(16*time.Minute + time.Minute + 59*time.Second)
	if got := calls.Load(); got != 2 {
		t.Fatalf("before second retry due calls = %d, want 2", got)
	}
	f.sweepAfter(18 * time.Minute)
	if got := calls.Load(); got != 3 {
		t.Fatalf("after two-minute retry calls = %d, want 3", got)
	}
	entries := f.journal()
	if len(entries) != 1 || entries[0].Content != idleChiefCheckpoint {
		t.Fatalf("journal = %#v, want recovered checkpoint", entries)
	}
	// The successful retry cleared the retry state; no further archive runs happen.
	f.sweepAfter(40 * time.Minute)
	if got := calls.Load(); got != 3 {
		t.Fatalf("after recovered archive further sweeps ran %d times, want 3 total", got)
	}
}

func TestArchiveRetryStopsOnContextCancellation(t *testing.T) {
	bridge, _, _, _, _ := newChiefArchiveFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bridge.transientRetryDelays = []time.Duration{time.Second}
	bridge.retryWait = func(ctx context.Context, _ time.Duration) error {
		cancel()
		return ctx.Err()
	}
	var calls int
	bridge.archiveRunner = func(string) (string, error) {
		calls++
		return "", errors.New("502 Bad Gateway")
	}
	err := bridge.archiveTranscript(ctx, &store.AgentRecord{ID: "archive-cancel"}, func() []chief.TranscriptMessage {
		return []chief.TranscriptMessage{{Seq: 1, Role: "user", Text: "hello"}}
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("archive cancellation = (%v, calls=%d), want context.Canceled after one attempt", err, calls)
	}
}

func TestIdleArchiveRetryBackoffCapsAtFiveMinutes(t *testing.T) {
	f := newIdleChiefFixture(t)
	f.bridge.transientRetryDelays = []time.Duration{}
	var calls atomic.Int32
	f.bridge.archiveRunner = func(string) (string, error) {
		calls.Add(1)
		return "", errors.New("502 Bad Gateway")
	}
	f.sweep()
	for i, offset := range []time.Duration{
		15 * time.Minute,
		16 * time.Minute,
		18 * time.Minute,
		22 * time.Minute,
	} {
		f.sweepAfter(offset)
		if got := calls.Load(); got != int32(i+1) {
			t.Fatalf("after sweep %d calls = %d, want %d", i+1, got, i+1)
		}
	}
	f.bridge.mu.Lock()
	delay := f.bridge.archiveRetryDelay[f.rec.ID]
	f.bridge.mu.Unlock()
	if delay != 5*time.Minute {
		t.Fatalf("capped retry delay = %s, want 5m", delay)
	}
	f.sweepAfter(26*time.Minute + 59*time.Second)
	if got := calls.Load(); got != 4 {
		t.Fatalf("before five-minute retry calls = %d, want 4", got)
	}
	f.sweepAfter(27 * time.Minute)
	if got := calls.Load(); got != 5 {
		t.Fatalf("after five-minute retry calls = %d, want 5", got)
	}
}

func TestIdleArchiveRetryStateClearsOnActivityAndPrune(t *testing.T) {
	f := newIdleChiefFixture(t)
	f.bridge.transientRetryDelays = []time.Duration{}
	var calls atomic.Int32
	f.bridge.archiveRunner = func(string) (string, error) {
		calls.Add(1)
		return "", errors.New("502 Bad Gateway")
	}
	f.sweep()
	f.sweepAfter(15 * time.Minute)
	f.bridge.mu.Lock()
	_, scheduled := f.bridge.archiveRetryAt[f.rec.ID]
	f.bridge.mu.Unlock()
	if !scheduled {
		t.Fatal("transient idle failure did not schedule a retry")
	}
	f.bridge.noteActivityAt(f.rec.ID, f.now.Add(15*time.Minute))
	f.bridge.mu.Lock()
	_, retryAt := f.bridge.archiveRetryAt[f.rec.ID]
	_, retryDelay := f.bridge.archiveRetryDelay[f.rec.ID]
	f.bridge.mu.Unlock()
	if retryAt || retryDelay {
		t.Fatal("activity did not clear the idle archive retry state")
	}

	f.sweepAfter(30 * time.Minute)
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls after full idle window = %d, want 2", got)
	}
	f.bridge.pruneLastActivity(nil)
	f.bridge.mu.Lock()
	_, retryAt = f.bridge.archiveRetryAt[f.rec.ID]
	_, retryDelay = f.bridge.archiveRetryDelay[f.rec.ID]
	f.bridge.mu.Unlock()
	if retryAt || retryDelay {
		t.Fatal("prune did not clear the idle archive retry state")
	}
}

func TestIdleArchiveNonTransientFailureWaitsFullWindow(t *testing.T) {
	f := newIdleChiefFixture(t)
	f.bridge.transientRetryDelays = []time.Duration{}
	var calls atomic.Int32
	f.bridge.archiveRunner = func(string) (string, error) {
		calls.Add(1)
		return "", errors.New("archiver down")
	}
	f.sweep()
	f.sweepAfter(15 * time.Minute)
	if got := calls.Load(); got != 1 {
		t.Fatalf("first idle sweep calls = %d, want 1", got)
	}
	f.bridge.mu.Lock()
	_, scheduled := f.bridge.archiveRetryAt[f.rec.ID]
	f.bridge.mu.Unlock()
	if scheduled {
		t.Fatal("non-transient idle failure scheduled a quick retry")
	}
	f.sweepAfter(29*time.Minute + 59*time.Second)
	if got := calls.Load(); got != 1 {
		t.Fatalf("before full window elapsed calls = %d, want 1", got)
	}
	f.sweepAfter(30 * time.Minute)
	if got := calls.Load(); got != 2 {
		t.Fatalf("after second full window calls = %d, want 2", got)
	}
}
