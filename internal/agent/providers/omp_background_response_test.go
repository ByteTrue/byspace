package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/testutil/idlenative"
)

// Controlled OMP peer publishes a cancelable roster and writes the mailbox response itself.
// Direct response mode lets the Windows share-lock test deny Go reads while the fixture still writes.
const ompBackgroundFixturePeer = `
import { randomUUID } from "node:crypto";
import { appendFileSync, readFileSync, renameSync, unlinkSync, writeFileSync } from "node:fs";
import { createInterface } from "node:readline";
import { dirname, join } from "node:path";

const extensionIndex = process.argv.indexOf("--extension");
if (extensionIndex < 0 || !process.argv[extensionIndex + 1]) throw new Error("Missing extension");
const directory = dirname(process.argv[extensionIndex + 1]);
const requestPath = join(directory, "control-request.json");
const responsePath = join(directory, "control-response.json");
const log = process.env.BYSPACE_OMP_FIXTURE_LOG;
const mode = process.env.BYSPACE_OMP_FIXTURE_MODE || "accepted";
const directResponse = process.env.BYSPACE_OMP_FIXTURE_DIRECT === "1";
const sessionId = "fixture-native-session";
const generation = "fixture-generation";
const send = (value) => process.stdout.write(JSON.stringify(value) + "\n");
const record = (value) => appendFileSync(log, JSON.stringify(value) + "\n");
let jobs = [{ id: "job-1", type: "bash", label: "Build", command: "fixture-build" }];
let handled = "";

function publish() {
  const control = { v: 1, capability: "cancelAsyncJob", generation, sessionId };
  send({
    type: "extension_ui_request",
    method: "setStatus",
    statusKey: "byspace:background-work",
    statusText: JSON.stringify({ v: 1, jobs, control }),
  });
}

function writeResponse(text) {
  if (directResponse) {
    writeFileSync(responsePath, text, { mode: 0o600 });
    return;
  }
  const temporary = join(directory, randomUUID() + ".tmp");
  try {
    writeFileSync(temporary, text, { mode: 0o600 });
    renameSync(temporary, responsePath);
  } finally {
    try { unlinkSync(temporary); } catch {}
  }
}

function receive() {
  let request;
  try { request = JSON.parse(readFileSync(requestPath, "utf8")); }
  catch { return; }
  if (typeof request.requestId !== "string" || request.requestId === handled) return;
  handled = request.requestId;
  record({ event: "request", requestId: request.requestId, jobId: request.jobId });
  if (mode === "malformed") {
    writeResponse("{");
    record({ event: "responseWritten", requestId: request.requestId, mode });
    return;
  }
  const result = { v: 1, requestId: request.requestId, generation, sessionId, accepted: false };
  if (request.v !== 1 || request.generation !== generation || request.sessionId !== sessionId) {
    result.error = "OMP background-job session changed";
  } else if (typeof request.jobId !== "string") {
    result.error = "Invalid OMP background-job id";
  } else {
    const job = jobs.find((candidate) => candidate.id === request.jobId);
    if (!job) {
      result.error = "OMP background job is no longer running";
    } else if (mode === "error") {
      result.error = "native cancellation failed";
    } else if (mode === "stale-generation") {
      result.generation = "stale-generation";
      result.accepted = true;
    } else {
      result.accepted = true;
      record({ event: "nativeCancel", jobId: job.id, requestId: request.requestId });
      if (mode !== "lingering") jobs = jobs.filter((candidate) => candidate.id !== job.id);
    }
  }
  writeResponse(JSON.stringify(result));
  record({ event: "responseWritten", requestId: request.requestId, mode, accepted: result.accepted, error: result.error ?? null });
  publish();
}

send({ type: "ready", protocolVersion: 1 });
publish();
const timer = setInterval(() => {
  try { receive(); } catch (error) { record({ event: "fixtureError", error: String(error) }); }
  publish();
}, 10);
timer.unref?.();

const input = createInterface({ input: process.stdin });
input.on("line", (line) => {
  const request = JSON.parse(line);
  record({ event: "requestReceived", type: request.type });
  if (request.type === "prompt" || request.type === "bash") {
    throw new Error("Control must not reach a prompt or shell route");
  }
  let data = {};
  if (request.type === "get_state") {
    data = {
      sessionId,
      sessionFile: "fixture-native-session.jsonl",
      isSettled: true,
      hasPendingAsyncWork: false,
      isStreaming: false,
      isCompacting: false,
      queuedMessageCount: 0,
    };
  }
  send({ type: "response", command: request.type, id: request.id, success: true, data });
});
input.on("close", () => {
  clearInterval(timer);
  process.exit(0);
});
`

type ompBackgroundFixtureConfig struct {
	mode   string
	direct bool
}

func startOMPControlledJobPeer(t *testing.T, cfg ompBackgroundFixtureConfig) (*OMPManagedSession, string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	node, err = filepath.Abs(node)
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "omp-background-controlled.mjs")
	if err := os.WriteFile(script, []byte(ompBackgroundFixturePeer), 0600); err != nil {
		t.Fatal(err)
	}
	script, err = filepath.Abs(script)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{script}
	idlenative.ValidateExecutable(t, node, args)
	idlenative.ValidateExecutable(t, script, nil)
	log := filepath.Join(t.TempDir(), "native.jsonl")
	env := []string{
		"SystemRoot=" + os.Getenv("SystemRoot"),
		"BYSPACE_OMP_FIXTURE_LOG=" + log,
		"BYSPACE_OMP_FIXTURE_MODE=" + cfg.mode,
	}
	if cfg.direct {
		env = append(env, "BYSPACE_OMP_FIXTURE_DIRECT=1")
	}
	session, err := StartOMPSession(LaunchConfig{Provider: "omp", Cwd: t.TempDir(), Env: env}, node, args)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	if _, err := session.GetState(t.Context()); err != nil {
		t.Fatal(err)
	}
	return session, log
}

func requireOMPFixtureJob(t *testing.T, s *OMPManagedSession) {
	t.Helper()
	tasks := awaitOMPJobs(t, s)
	if len(tasks) != 1 || tasks[0].ID != "job-1" || !tasks[0].CanStop {
		t.Fatalf("native job capability missing: %+v", tasks)
	}
}

func awaitOMPFixtureEvent(t *testing.T, logPath, event string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	needle := `"event":"` + event + `"`
	for {
		data, err := os.ReadFile(logPath)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if strings.Contains(string(data), needle) {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("fixture event %q did not arrive", event)
		case <-ticker.C:
		}
	}
}

func awaitOMPRosterLen(t *testing.T, s *OMPManagedSession, want int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		jobs, observed, valid := s.OMPBackgroundWorkSnapshot()
		if observed && valid && len(jobs) == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("native roster length = %d (observed=%t valid=%t), want %d", len(jobs), observed, valid, want)
		case <-ticker.C:
		}
	}
}

func TestNativeJobsOMPStopResponseSemantics(t *testing.T) {
	cases := []struct {
		name      string
		mode      string
		wantError string
	}{
		{name: "error response", mode: "error", wantError: "OMP background-job stop: native cancellation failed"},
		{name: "malformed response", mode: "malformed", wantError: "invalid OMP background-job stop response"},
		{name: "stale generation", mode: "stale-generation", wantError: "OMP background-job stop response belongs to another session"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, log := startOMPControlledJobPeer(t, ompBackgroundFixtureConfig{mode: tc.mode})
			requireOMPFixtureJob(t, s)
			tasks, err := s.ManageBackgroundTerminal(t.Context(), "job-1")
			if err == nil || err.Error() != tc.wantError {
				t.Fatalf("stop error = %v, want %q", err, tc.wantError)
			}
			if len(tasks) != 0 {
				t.Fatalf("failed stop returned tasks: %+v", tasks)
			}
			if cancels := ompFixtureEventCount(t, log, "nativeCancel"); cancels != 0 {
				t.Fatalf("native cancel count = %d for mode %s", cancels, tc.mode)
			}
			remaining, listErr := s.ManageBackgroundTerminal(t.Context(), "")
			if listErr != nil || len(remaining) != 1 {
				t.Fatalf("remaining roster = %+v %v, want 1", remaining, listErr)
			}
			if _, statErr := os.Stat(filepath.Join(s.backgroundControlDir, "control-request.json")); !os.IsNotExist(statErr) {
				t.Fatalf("stop left control request: %v", statErr)
			}
		})
	}
}

func TestNativeJobsOMPAcceptedStopRequiresTerminalConfirmation(t *testing.T) {
	s, log := startOMPControlledJobPeer(t, ompBackgroundFixtureConfig{mode: "lingering"})
	requireOMPFixtureJob(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	poll := make(chan time.Time)
	done := make(chan error, 1)
	go func() {
		tasks, err := s.stopOMPBackgroundJobWithPoll(ctx, "job-1", poll)
		if err == nil {
			err = fmt.Errorf("lingering stop returned tasks: %+v", tasks)
		}
		done <- err
	}()
	awaitOMPFixtureEvent(t, log, "responseWritten")
	for range 2 {
		select {
		case poll <- time.Now():
		case err := <-done:
			t.Fatalf("accepted stop settled before terminal confirmation: %v", err)
		case <-time.After(3 * time.Second):
			t.Fatal("stop did not reach retry wait")
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || err.Error() != "OMP background-job stop confirmation: context canceled" {
			t.Fatalf("lingering stop error = %v, want confirmation cancellation", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("lingering stop did not stop on cancellation")
	}
	if cancels := ompFixtureEventCount(t, log, "nativeCancel"); cancels != 1 {
		t.Fatalf("native cancel count = %d, want 1", cancels)
	}
	remaining, err := s.ManageBackgroundTerminal(t.Context(), "")
	if err != nil || len(remaining) != 1 {
		t.Fatalf("nonterminal job disappeared: %+v %v", remaining, err)
	}
	if _, err := os.Stat(filepath.Join(s.backgroundControlDir, "control-request.json")); !os.IsNotExist(err) {
		t.Fatalf("lingering stop left control request: %v", err)
	}
}

func TestNativeJobsOMPStopReportsNonSharingResponseReadError(t *testing.T) {
	s, _ := startOMPControlledJobPeer(t, ompBackgroundFixtureConfig{mode: "accepted"})
	requireOMPFixtureJob(t, s)
	responsePath := filepath.Join(s.backgroundControlDir, "control-response.json")
	if err := os.Mkdir(responsePath, 0700); err != nil {
		t.Fatal(err)
	}
	poll := make(chan time.Time)
	done := make(chan error, 1)
	go func() {
		_, err := s.stopOMPBackgroundJobWithPoll(t.Context(), "job-1", poll)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "read OMP background-job stop") {
			t.Fatalf("non-sharing read error = %v, want reported read error", err)
		}
		if strings.Contains(err.Error(), "confirmation") {
			t.Fatalf("non-sharing read error was retried as confirmation: %v", err)
		}
	case poll <- time.Now():
		t.Fatal("non-sharing response read error was retried instead of reported")
	case <-time.After(3 * time.Second):
		t.Fatal("non-sharing response read error did not settle")
	}
	if _, err := os.Stat(filepath.Join(s.backgroundControlDir, "control-request.json")); !os.IsNotExist(err) {
		t.Fatalf("failed stop left control request: %v", err)
	}
}

func ompFixtureEventCount(t *testing.T, logPath, event string) int {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode fixture log: %v\n%s", err, line)
		}
		if record["event"] == event {
			count++
		}
	}
	return count
}
