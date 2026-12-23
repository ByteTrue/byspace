package providers

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/testutil/idlenative"
)

func startOMPJobPeer(t *testing.T, mode string) (*OMPManagedSession, string, string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	node, err = filepath.Abs(node)
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("testdata/omp-background-peer.mjs")
	if err != nil {
		t.Fatal(err)
	}
	args := []string{script}
	idlenative.ValidateExecutable(t, node, args)
	idlenative.ValidateExecutable(t, script, nil)
	log := filepath.Join(t.TempDir(), "native.jsonl")
	control := filepath.Join(t.TempDir(), "control.json")
	if err := os.WriteFile(control, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	idlenative.ValidateExecutable(t, control, nil)
	env := []string{"SystemRoot=" + os.Getenv("SystemRoot"), "BYSPACE_OMP_PEER_LOG=" + log, "BYSPACE_OMP_PEER_MODE=" + mode, "BYSPACE_OMP_PEER_CONTROL=" + control}
	session, err := StartOMPSession(LaunchConfig{Provider: "omp", Cwd: t.TempDir(), Env: env}, node, args)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	if _, err := session.GetState(t.Context()); err != nil {
		t.Fatal(err)
	}
	return session, log, control
}

func awaitOMPJobs(t *testing.T, s *OMPManagedSession) []sdk.BackgroundTask {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		tasks, err := s.ManageBackgroundTerminal(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(tasks) > 0 {
			return tasks
		}
		select {
		case <-ctx.Done():
			t.Fatal("native roster did not arrive")
		case <-ticker.C:
		}
	}
}

func TestNativeJobsOMPStructuredCancellation(t *testing.T) {
	s, log, _ := startOMPJobPeer(t, "supported")
	tasks := awaitOMPJobs(t, s)
	if len(tasks) != 1 || tasks[0].ID != "job-1" || !tasks[0].CanStop {
		t.Fatalf("native stop capability missing: %+v", tasks)
	}
	tasks, err := s.ManageBackgroundTerminal(t.Context(), "job-1")
	if err != nil || len(tasks) != 0 {
		t.Fatalf("native stop = %+v %v", tasks, err)
	}
	bytes, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(bytes), `"nativeCancel":"job-1"`) || strings.Contains(string(bytes), `"type":"prompt"`) {
		t.Fatalf("wrong native control: %s", bytes)
	}
	jobs, observed, valid := s.OMPBackgroundWorkSnapshot()
	if !observed || !valid || len(jobs) != 0 {
		t.Fatalf("safety roster not refreshed: %+v %t %t", jobs, observed, valid)
	}
	if _, err := s.GetState(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireNativeIdle(t, s, true)
}

func TestNativeJobsOMPUnavailableAndRejectedStops(t *testing.T) {
	for _, mode := range []string{"unsupported", "denied", "throw"} {
		t.Run(mode, func(t *testing.T) {
			s, log, _ := startOMPJobPeer(t, mode)
			tasks := awaitOMPJobs(t, s)
			if tasks[0].CanStop != (mode != "unsupported") {
				t.Fatalf("wrong capability: %+v", tasks)
			}
			if _, err := s.ManageBackgroundTerminal(t.Context(), "job-1"); err == nil {
				t.Fatal("rejected stop succeeded")
			}
			tasks, err := s.ManageBackgroundTerminal(t.Context(), "")
			if err != nil || len(tasks) != 1 {
				t.Fatalf("failed stop changed native roster: %+v %v", tasks, err)
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "unsupported" && strings.Contains(string(data), `"nativeCancel"`) {
				t.Fatalf("unavailable stop reached native context: %s", data)
			}
		})
	}
}

func TestNativeJobsOMPRejectsUnknownIDsAndStaleSession(t *testing.T) {
	s, log, control := startOMPJobPeer(t, "supported")
	awaitOMPJobs(t, s)
	for _, id := range []string{"foreign", "/jobs kill all", "job-1\nother"} {
		if _, err := s.ManageBackgroundTerminal(t.Context(), id); err == nil {
			t.Fatalf("accepted unowned id %q", id)
		}
	}
	data, _ := json.Marshal(map[string]any{"sessionId": "replacement-native-session"})
	if err := os.WriteFile(control, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ManageBackgroundTerminal(t.Context(), "job-1"); err == nil {
		t.Fatal("stale owner authorized stop")
	}
	logBytes, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logBytes), `"nativeCancel"`) {
		t.Fatalf("stale or unknown request reached native cancel: %s", logBytes)
	}
}

func TestNativeJobsOMPRejectsAmbiguousInventory(t *testing.T) {
	s, log, control := startOMPJobPeer(t, "supported")
	awaitOMPJobs(t, s)
	row := map[string]any{"id": "duplicate", "type": "bash", "label": "Build"}
	raw, _ := json.Marshal(map[string]any{"jobs": []any{row, row}})
	if err := os.WriteFile(control, raw, 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		jobs, _, valid := s.OMPBackgroundWorkSnapshot()
		if !valid {
			break
		}
		if len(jobs) == 2 {
			t.Fatal("duplicate native IDs were accepted as a valid inventory")
		}
		select {
		case <-deadline.C:
			t.Fatal("ambiguous native inventory was not invalidated")
		case <-ticker.C:
		}
	}
	if _, err := s.ManageBackgroundTerminal(t.Context(), "duplicate"); err == nil {
		t.Fatal("ambiguous job was stoppable")
	}
	requireNativeIdle(t, s, false)
	bytes, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bytes), `"nativeCancel"`) {
		t.Fatalf("ambiguous job reached cancellation: %s", bytes)
	}
}

func TestNativeJobsOMPIgnoresPriorResponse(t *testing.T) {
	s, _, _ := startOMPJobPeer(t, "supported")
	awaitOMPJobs(t, s)
	response := filepath.Join(s.backgroundControlDir, "control-response.json")
	if err := os.WriteFile(response, []byte(`{"v":1,"requestId":"old-request","accepted":false,"error":"old failure"}`), 0600); err != nil {
		t.Fatal(err)
	}
	tasks, err := s.ManageBackgroundTerminal(t.Context(), "job-1")
	if err != nil || len(tasks) != 0 {
		t.Fatalf("stale result replaced current outcome: %+v %v", tasks, err)
	}
	directory := s.backgroundControlDir
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(directory); !os.IsNotExist(err) {
		t.Fatalf("control files survived close: %v", err)
	}
}

func TestNativeJobsOMPRequiresTerminalConfirmation(t *testing.T) {
	s, log, _ := startOMPJobPeer(t, "lingering")
	awaitOMPJobs(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := s.ManageBackgroundTerminal(ctx, "job-1"); done <- err }()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		data, _ := os.ReadFile(log)
		if strings.Contains(string(data), `"nativeCancel":"job-1"`) {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("stop settled before native call: %v", err)
		case <-deadline.C:
			t.Fatal("native cancellation was not reached")
		case <-ticker.C:
		}
	}
	select {
	case err := <-done:
		t.Fatalf("accepted cancellation was mistaken for a terminal: %v", err)
	default:
	}
	requireNativeIdle(t, s, false)
	cancel()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("pending confirmation = %v", err)
	}
	tasks, err := s.ManageBackgroundTerminal(t.Context(), "")
	if err != nil || len(tasks) != 1 {
		t.Fatalf("nonterminal job disappeared: %+v %v", tasks, err)
	}
	if _, err := os.Stat(filepath.Join(s.backgroundControlDir, "control-request.json")); !os.IsNotExist(err) {
		t.Fatalf("cancelled request left a control behind: %v", err)
	}
}
