package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/idlenative"
)

// All native families use this same authenticated RPC/replacement lane. The provider here is
// a real OMP adapter over a controlled subprocess, not an implementation of ManagedSession.
func TestNativeJobsRPCPreservesCapabilityAndAccess(t *testing.T) {
	srv, clock := newIdleCleanupTestServer(t)
	exe, args, env, control := idlenative.Launch(t, "omp")
	cwd := t.TempDir()
	sess, err := providers.StartOMPSession(providers.LaunchConfig{Provider: "omp", Cwd: cwd, Env: env}, exe, args)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	rec := idleTestAgentRecord(idleTestWorkspace(t, srv, cwd), "native-jobs", "omp", clock.Now().Add(-time.Hour))
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	srv.agents[rec.ID] = &managedAgent{record: rec, session: sess}
	idlenative.Write(t, control, idlenative.Control{State: idlenative.Settled(), Events: []map[string]any{{"type": "extension_ui_request", "method": "setStatus", "statusKey": "byspace:background-work", "statusText": `{"v":1,"jobs":[{"id":"job","type":"future-kind","label":"Native job"}]}`}}})
	if _, err := sess.GetState(t.Context()); err != nil {
		t.Fatal(err)
	}
	call := func(task string, permissions []string) map[string]any {
		t.Helper()
		sink := &recordingSink{}
		srv.SetSinkPermissions(sink, permissions)
		raw, _ := json.Marshal(map[string]any{"type": "agent.pi.manage_background_terminal.request", "requestId": "r", "agentId": rec.ID, "taskId": task})
		srv.handleSessionMessage(context.Background(), sink, raw)
		if len(sink.texts) != 1 {
			t.Fatalf("response=%v", sink.texts)
		}
		var envelope struct {
			Message struct {
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(sink.texts[0]), &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Message.Payload
	}
	read := []string{"workspace.read"}
	write := []string{"workspace.read", "workspace.write"}
	result := call("", read)
	if result["error"] != nil {
		t.Fatal(result)
	}
	tasks := result["tasks"].([]any)
	task := tasks[0].(map[string]any)
	if task["canStop"] != false || task["kind"] != "future-kind" {
		t.Fatalf("capability overwritten: %v", task)
	}
	if result := call("job", read); !strings.Contains(result["error"].(string), "workspace.write") {
		t.Fatal(result)
	}
	if result := call("job", write); !strings.Contains(result["error"].(string), "no longer stoppable") {
		t.Fatal(result)
	}
	// Stale client job IDs never become control text, even with write permission.
	if result := call("missing /jobs kill all", write); !strings.Contains(result["error"].(string), "no longer stoppable") {
		t.Fatal(result)
	}
	archived := clock.Now().Format(time.RFC3339Nano)
	rec.ArchivedAt = &archived
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if result := call("", read); !strings.Contains(result["error"].(string), "no longer active") {
		t.Fatal(result)
	}
	srv.mu.Lock()
	delete(srv.agents, rec.ID)
	srv.mu.Unlock()
	if result := call("", read); !strings.Contains(result["error"].(string), "running agent") {
		t.Fatal(result)
	}
}
