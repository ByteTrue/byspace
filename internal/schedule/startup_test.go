package schedule

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func checkManualOverlap(t *testing.T, svc *Service, id string) {
	t.Helper()
	duplicate := make(chan error, 1)
	go func() {
		_, err := svc.RunOnce(t.Context(), id)
		duplicate <- err
	}()
	synctest.Wait()
	select {
	case err := <-duplicate:
		if err == nil || !strings.Contains(err.Error(), "already running") {
			t.Errorf("duplicate request: %v", err)
		}
	default:
		t.Error("duplicate request queued")
	}
}

func TestManualRunDuringStartup(t *testing.T) {
	for _, action := range []string{"stop", "finish startup"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				created := mustCreate(t, h, CreateInput{
					Target:  Target{Type: "agent", AgentID: "11111111-1111-4111-8111-111111111111"},
					Cadence: cron("0 11 * * *"), MaxRuns: intPtr(2),
				})
				checking, release := make(chan struct{}), make(chan struct{})
				h.svc.hooks.AgentLive = func(string) (bool, error) {
					close(checking)
					<-release
					return true, nil
				}
				go h.svc.Start()
				<-checking
				done := make(chan error, 1)
				go func() {
					_, err := h.svc.RunOnce(t.Context(), created.ID)
					done <- err
				}()
				synctest.Wait()
				if h.runCount() != 0 || len(done) != 0 {
					t.Error("manual request did not wait for startup")
				}
				checkManualOverlap(t, h.svc, created.ID)
				if action == "stop" {
					go h.svc.Stop()
					synctest.Wait()
					if len(done) != 1 {
						t.Error("stop did not release the waiting request")
					}
				}
				close(release)
				err := <-done
				h.svc.Stop()
				got, readErr := NewService(h.homeDir, Hooks{}).Inspect(created.ID)
				if readErr != nil || got.Status != "active" || got.NextRunAt == nil || *got.NextRunAt != *created.NextRunAt ||
					got.MaxRuns == nil || *got.MaxRuns != 2 {
					t.Fatalf("saved schedule: %+v, %v", got, readErr)
				}
				if action == "stop" {
					if !errors.Is(err, context.Canceled) || h.runCount() != 0 || len(got.Runs) != 0 || got.LastRunAt != nil {
						t.Fatalf("stopped before dispatch: %+v, %v", got, err)
					}
				} else if err != nil || h.runCount() != 1 || len(got.Runs) != 1 || got.Runs[0].Status != "succeeded" {
					t.Fatalf("manual dispatch after startup: %+v, %v", got, err)
				}
			})
		})
	}
}

func TestInterruptedManualRunAcrossRestart(t *testing.T) {
	for _, phase := range []string{"before association", "after association"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				created := mustCreate(t, h, CreateInput{Cadence: every(60_000), MaxRuns: intPtr(2), RunOnCreate: boolPtr(false)})
				var agent *string
				if phase == "after association" {
					agent = stringPtr("33333333-3333-4333-8333-333333333333")
				}
				// Lose the terminal write at shutdown, leaving the actual saved claim.
				h.svc.files = rejectTerminalWrite{h.svc.files}
				h.execute = func(ctx context.Context, _ StoredSchedule, run RunHandle) (ExecutionResult, error) {
					run.RecordWorkspace("wks_test", agent)
					<-ctx.Done()
					return ExecutionResult{}, ctx.Err()
				}
				done := make(chan error, 1)
				go func() {
					_, err := h.svc.RunOnce(t.Context(), created.ID)
					done <- err
				}()
				synctest.Wait()
				checkManualOverlap(t, h.svc, created.ID)
				h.svc.Stop()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				before, err := h.svc.Logs(created.ID)
				if err != nil || len(before) != 1 || before[0].Status != "running" {
					t.Fatalf("saved claim: %+v, %v", before, err)
				}
				broken := filepath.Join(h.homeDir, "schedules", "bad0bad0.json")
				if err := os.WriteFile(broken, []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
				h.clock.Set(h.clock.Now().Add(5 * time.Minute))
				h.execute = nil
				h.svc = NewService(h.homeDir, h.svc.hooks)
				checkedOverlap := false
				h.svc.hooks.ArchiveWorkspace = func(string) error {
					checkManualOverlap(t, h.svc, created.ID)
					checkedOverlap = true
					return nil
				}
				h.svc.Start()
				defer h.svc.Stop()
				if !checkedOverlap {
					t.Fatal("did not exercise manual admission during recovery")
				}
				h.svc.Tick()
				synctest.Wait()
				got, err := h.svc.Inspect(created.ID)
				if err != nil || len(got.Runs) != 1 || h.runCount() != 1 || got.NextRunAt == nil || *got.NextRunAt != "2026-11-02T10:06:00.000Z" {
					t.Fatalf("stale slots after restart: %+v, %v", got, err)
				}
				run := got.Runs[0]
				if run.ID != before[0].ID || run.Status != "failed" || run.EndedAt == nil || run.Error == nil ||
					run.Output != nil || run.WorkspaceID == nil || *run.WorkspaceID != "wks_test" ||
					(run.AgentID == nil) != (agent == nil) || agent != nil && *run.AgentID != *agent {
					t.Fatalf("recovered receipt: %+v", run)
				}
				h.clock.Set(h.clock.Now().Add(time.Minute))
				h.svc.Tick()
				synctest.Wait()
				h.svc.Stop()
				final, err := NewService(h.homeDir, Hooks{}).Inspect(created.ID)
				if err != nil || final.Status != "completed" || final.NextRunAt != nil || final.MaxRuns == nil || *final.MaxRuns != 2 ||
					h.runCount() != 2 || len(final.Runs) != 2 || final.Runs[0].ID != run.ID || final.Runs[0].Status != "failed" ||
					final.Runs[1].ScheduledFor != *got.NextRunAt || final.Runs[1].Status != "succeeded" {
					t.Fatalf("next distinct slot and saved cap: %+v, %v", final, err)
				}
			})
		})
	}
}
