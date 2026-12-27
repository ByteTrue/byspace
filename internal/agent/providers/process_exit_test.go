package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

const processExitHelperEnv = "BYSPACE_PROCESS_EXIT_HELPER"

func TestProcessExitSubprocessHelper(t *testing.T) {
	mode := os.Getenv(processExitHelperEnv)
	if mode == "" {
		return
	}
	if slices.Contains(os.Args, "--version") {
		if mode == "codex" {
			fmt.Println("codex-cli 0.128.0")
		} else {
			fmt.Println("1.2.3")
		}
		os.Exit(0)
	}
	switch mode {
	case "codex":
		os.Exit(runProcessExitCodexHelper())
	case "opencode":
		if os.Getenv("BYSPACE_TREE_READY") != "" {
			startShutdownLeaf()
		}
		os.Exit(runProcessExitOpenCodeHelper())
	case "omp":
		os.Exit(runProcessExitOMPHelper())
	default:
		os.Exit(2)
	}
}

func runProcessExitCodexHelper() int {
	capturePath := os.Getenv("BYSPACE_CODEX_CAPTURE_PATH")
	var captureMu sync.Mutex
	recordRequest := func(req map[string]any) {
		if capturePath == "" {
			return
		}
		line, err := json.Marshal(req)
		if err != nil {
			return
		}
		captureMu.Lock()
		defer captureMu.Unlock()
		f, err := os.OpenFile(capturePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		_, _ = f.Write(append(line, '\n'))
		_ = f.Close()
	}

	decoder := json.NewDecoder(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	for {
		var req map[string]any
		if err := decoder.Decode(&req); err != nil {
			if err == io.EOF {
				return 0
			}
			return 2
		}
		recordRequest(req)
		id := req["id"]
		method, _ := req["method"].(string)
		var result map[string]any
		switch method {
		case "initialize":
			result = map[string]any{"userAgent": "codex-cli/0.128.0"}
		case "model/list":
			result = map[string]any{"data": []any{map[string]any{"id": "gpt-5.4", "isDefault": true}}}
		case "thread/start":
			result = map[string]any{"thread": map[string]any{"id": "thread-helper-1"}}
		case "collaborationMode/list":
			result = map[string]any{"data": []any{
				map[string]any{"name": "Default", "mode": "code"},
				map[string]any{"name": "Plan", "mode": "plan", "developer_instructions": "read only plan"},
			}}
		case "turn/start":
			result = map[string]any{"turn": map[string]any{"id": "turn-helper-1"}}
			if os.Getenv("BYSPACE_CODEX_CRASH_ON_TURN") == "1" {
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
				return 1
			}
		default:
			result = map[string]any{}
		}
		if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result}); err != nil {
			return 2
		}
	}
}

func runProcessExitOpenCodeHelper() int {
	port := ""
	for i := 0; i < len(os.Args)-1; i++ {
		if os.Args[i] == "--port" {
			port = os.Args[i+1]
			break
		}
	}
	if port == "" {
		return 2
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		return 2
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", http.StripPrefix("/api", mux))
	sessionSeq := 0
	var seqMu sync.Mutex
	mux.HandleFunc("/session", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("[]"))
			return
		}
		if r.Method == http.MethodPost {
			seqMu.Lock()
			sessionSeq++
			id := fmt.Sprintf("oc-sess-%d", sessionSeq)
			seqMu.Unlock()
			_, _ = fmt.Fprintf(w, `{"id":%q}`, id)
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/session/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/prompt_async") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	})
	mux.HandleFunc("/global/event", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
	})
	mux.HandleFunc("/command", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	})
	srv := &http.Server{Handler: mux}
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return 1
	}
	return 0
}

func waitForProcessExitEvent(t *testing.T, ch <-chan map[string]any, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev := <-ch:
			if ev["type"] == "process_exit" {
				return ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for process_exit event")
			return nil
		}
	}
}

func assertNoProcessExitEvent(t *testing.T, ch <-chan map[string]any, wait time.Duration) {
	t.Helper()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case ev := <-ch:
			if ev["type"] == "process_exit" {
				t.Fatalf("unexpected process_exit event after intentional close: %#v", ev)
			}
		case <-timer.C:
			return
		}
	}
}

func TestCodexProcessExitAndCloseSuppression(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	requireCodexTestCommand(t, exe, []string{"-test.run=^TestProcessExitSubprocessHelper$", "--"})
	helperArgs := []string{"-test.run=^TestProcessExitSubprocessHelper$", "--"}

	t.Run("unexpected_death_emits_process_exit_after_unlock", func(t *testing.T) {
		env := append(os.Environ(), processExitHelperEnv+"=codex")
		sess, err := startCodexSessionWithArgs(LaunchConfig{Provider: "codex", Cwd: t.TempDir(), Env: env}, exe, helperArgs)
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()

		events := make(chan map[string]any, 8)
		statusInCallback := make(chan string, 1)
		sess.OnEvent(func(ev map[string]any) {
			if ev["type"] == "process_exit" {
				statusInCallback <- sess.Status()
				_ = sess.Close()
			}
			events <- ev
		})

		if err := sess.cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}

		ev := waitForProcessExitEvent(t, events, 3*time.Second)
		errText, _ := ev["error"].(string)
		if !strings.Contains(errText, "codex process exited") {
			t.Fatalf("process_exit error = %q", errText)
		}
		if got := <-statusInCallback; got != "closed" {
			t.Fatalf("status inside callback = %q, want closed", got)
		}
		if sess.Status() != "closed" {
			t.Fatalf("Status() = %q, want closed", sess.Status())
		}
		if !strings.Contains(sess.LastError(), "codex process exited") {
			t.Fatalf("LastError() = %q", sess.LastError())
		}
		if err := sess.WaitForFinish(context.Background()); err == nil || !strings.Contains(err.Error(), "codex process exited") {
			t.Fatalf("late waiter did not receive retained crash: %v", err)
		}
	})

	t.Run("unexpected_death_mid_turn_releases_waiter", func(t *testing.T) {
		env := append(os.Environ(),
			processExitHelperEnv+"=codex",
			"BYSPACE_CODEX_CRASH_ON_TURN=1",
		)
		sess, err := startCodexSessionWithArgs(LaunchConfig{Provider: "codex", Cwd: t.TempDir(), Env: env}, exe, helperArgs)
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()

		events := make(chan map[string]any, 8)
		sess.OnEvent(func(ev map[string]any) { events <- ev })

		if err := sess.Prompt(context.Background(), "hello", nil); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if waitErr := sess.WaitForFinish(ctx); waitErr == nil {
			t.Fatal("WaitForFinish returned nil after unexpected process death")
		}
		waitForProcessExitEvent(t, events, 3*time.Second)
		if sess.Status() != "closed" {
			t.Fatalf("Status() = %q, want closed", sess.Status())
		}
		if turnID, _ := sess.ActiveTurn(); turnID != "" {
			t.Fatalf("ActiveTurn() = %q, want empty", turnID)
		}
	})

	t.Run("intentional_close_suppresses_process_exit", func(t *testing.T) {
		env := append(os.Environ(), processExitHelperEnv+"=codex")
		sess, err := startCodexSessionWithArgs(LaunchConfig{Provider: "codex", Cwd: t.TempDir(), Env: env}, exe, helperArgs)
		if err != nil {
			t.Fatal(err)
		}
		events := make(chan map[string]any, 8)
		sess.OnEvent(func(ev map[string]any) { events <- ev })

		if err := sess.Close(); err != nil {
			t.Fatal(err)
		}
		assertNoProcessExitEvent(t, events, 250*time.Millisecond)
		if sess.Status() != "closed" {
			t.Fatalf("Status() = %q, want closed", sess.Status())
		}
		if err := sess.WaitForFinish(context.Background()); err != nil {
			t.Fatalf("intentional close late wait: %v", err)
		}
	})
}

func TestCodexAutoReviewInitializesThreadReviewer(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	requireCodexTestCommand(t, exe, []string{"-test.run=^TestProcessExitSubprocessHelper$", "--"})
	for _, resume := range []bool{false, true} {
		t.Run(map[bool]string{false: "start", true: "resume"}[resume], func(t *testing.T) {
			capturePath := filepath.Join(t.TempDir(), "codex-requests.jsonl")
			if err := os.WriteFile(capturePath, nil, 0600); err != nil {
				t.Fatal(err)
			}
			requireCodexTestCommand(t, capturePath, nil)
			env := append(os.Environ(), processExitHelperEnv+"=codex", "BYSPACE_CODEX_CAPTURE_PATH="+capturePath)
			handle := ""
			if resume {
				handle = "thread-existing"
			}
			sess, err := startCodexSessionWithArgs(LaunchConfig{
				Provider: "codex", Cwd: t.TempDir(), Model: "gpt-5.4", ModeID: "auto-review", SessionHandle: handle, Env: env,
			}, exe, []string{"-test.run=^TestProcessExitSubprocessHelper$", "--"})
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			raw, err := os.ReadFile(capturePath)
			if err != nil {
				t.Fatal(err)
			}
			var threadParams map[string]any
			wantedMethod := "thread/start"
			if resume {
				wantedMethod = "thread/resume"
			}
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				var req map[string]any
				if json.Unmarshal([]byte(line), &req) != nil || req["method"] != wantedMethod {
					continue
				}
				threadParams, _ = req["params"].(map[string]any)
			}
			if threadParams == nil || threadParams["approvalsReviewer"] != "auto_review" {
				t.Fatalf("%s params = %#v", wantedMethod, threadParams)
			}
			if threadParams["approvalPolicy"] != "on-request" {
				t.Fatalf("%s approvalPolicy = %#v", wantedMethod, threadParams["approvalPolicy"])
			}
			sandbox, _ := threadParams["sandbox"].(string)
			if sandbox != "workspace-write" {
				t.Fatalf("%s sandbox = %q, want workspace-write", wantedMethod, sandbox)
			}
		})
	}
}

func runProcessExitOMPHelper() int {
	if os.Getenv("BYSPACE_OMP_FAIL_STDERR") == "1" {
		fmt.Fprintln(os.Stderr, "private login token fixture-secret C:/private/account.json")
		return 1
	}
	encoder := json.NewEncoder(os.Stdout)
	decoder := json.NewDecoder(os.Stdin)
	if encoder.Encode(map[string]any{"type": "ready", "protocolVersion": 1}) != nil {
		return 2
	}
	for {
		var request map[string]any
		if err := decoder.Decode(&request); err != nil {
			return 0
		}
		id := request["id"]
		command := request["type"]
		if command == "get_available_models" {
			if encoder.Encode(map[string]any{"type": "response", "id": id, "command": command, "success": true, "data": map[string]any{"models": []any{map[string]any{"provider": "openai", "id": "gpt-5", "name": "GPT-5", "reasoning": true, "thinking": map[string]any{"efforts": []string{"low", "high"}, "defaultLevel": "high"}}}}}) != nil {
				return 2
			}
			continue
		}
		if command == "set_fast_mode" {
			if encoder.Encode(map[string]any{"type": "response", "id": id, "command": command, "success": true, "data": map[string]any{"enabled": request["enabled"], "active": request["enabled"]}}) != nil {
				return 2
			}
			continue
		}
		if command == "prompt" {
			if encoder.Encode(map[string]any{"type": "extension_ui_request", "id": "approval-1", "method": "select", "title": "Allow tool: read", "options": []string{"Approve Once", "Deny"}}) != nil {
				return 2
			}
			var permissionResponse map[string]any
			if err := decoder.Decode(&permissionResponse); err != nil || permissionResponse["type"] != "extension_ui_response" || permissionResponse["id"] != "approval-1" || permissionResponse["value"] != "Approve Once" {
				return 3
			}
			for _, event := range []map[string]any{
				{"type": "agent_start"},
				{"type": "turn_start"},
				{"type": "tool_execution_start", "toolCallId": "tool-1", "toolName": "read", "args": map[string]any{"path": "README.md"}},
				{"type": "tool_execution_update", "toolCallId": "tool-1", "toolName": "read", "partialResult": map[string]any{"content": "partial"}},
				{"type": "tool_execution_end", "toolCallId": "tool-1", "toolName": "read", "result": map[string]any{"content": "done"}},
				{"type": "message_end", "message": map[string]any{"role": "assistant", "responseId": "response-1", "content": []any{map[string]any{"type": "text", "text": "OMP reply"}}}},
				{"type": "agent_end", "isTerminal": true},
			} {
				if encoder.Encode(event) != nil {
					return 2
				}
			}
		}
		if encoder.Encode(map[string]any{"type": "response", "id": id, "command": command, "success": true, "data": map[string]any{}}) != nil {
			return 2
		}
	}
}

func TestOMPStartupErrorDoesNotExposeStderrSecrets(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := LaunchConfig{
		Provider: "omp", Cwd: t.TempDir(),
		Env:            append(os.Environ(), processExitHelperEnv+"=omp", "BYSPACE_OMP_FAIL_STDERR=1"),
		ProviderConfig: map[string]any{"command": []any{exe, "-test.run=^TestProcessExitSubprocessHelper$", "--"}},
	}
	session, err := StartProviderSession(cfg)
	if err == nil && session != nil {
		_ = session.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "OMP exited before ready") {
		t.Fatalf("startup error = %v", err)
	}
	for _, secret := range []string{"fixture-secret", "C:/private/account.json", "private login token"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("startup error leaked %q: %v", secret, err)
		}
	}
}

func TestProbeOMPCatalogUsesNativeModelRPC(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := LaunchConfig{Provider: "omp", Cwd: t.TempDir(), Env: append(os.Environ(), processExitHelperEnv+"=omp"), ProviderConfig: map[string]any{"command": []any{exe, "-test.run=^TestProcessExitSubprocessHelper$", "--"}}}
	catalog := ProbeOMPCatalog(t.Context(), cfg)
	if catalog.Error != "" || !catalog.ModelsProvided || len(catalog.Models) != 1 {
		t.Fatalf("catalog = %+v", catalog)
	}
	model := catalog.Models[0]
	if model.ID != "openai/gpt-5" || model.DefaultThinkingOptionID != "high" || len(model.ThinkingOptions) != 3 {
		t.Fatalf("model = %+v", model)
	}
}

func TestConfiguredOMPUsesNativeJSONLSession(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := LaunchConfig{
		Provider: "byomp", Cwd: t.TempDir(), Env: append(os.Environ(), processExitHelperEnv+"=omp"),
		ProviderConfig: map[string]any{"extends": "omp", "command": []any{exe, "-test.run=^TestProcessExitSubprocessHelper$", "--"}},
	}
	session, err := StartProviderSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	permissionEvents := make(chan map[string]any, 1)
	var streamEvents []map[string]any
	unsubscribe := session.OnEvent(func(event map[string]any) {
		if event["type"] == "permission_requested" {
			permissionEvents <- event
		}
		streamEvents = append(streamEvents, event)
	})
	defer unsubscribe()
	promptDone := make(chan error, 1)
	go func() { promptDone <- session.Prompt(t.Context(), "hello OMP", nil) }()
	select {
	case event := <-permissionEvents:
		request, _ := event["request"].(map[string]any)
		if request["id"] != "approval-1" || request["kind"] != "tool" {
			t.Fatalf("permission request = %#v", request)
		}
		if len(session.PendingPermissions()) != 1 {
			t.Fatal("pending OMP permission missing")
		}
		if err := session.RespondToPermission("approval-1", map[string]any{"behavior": "allow", "selectedActionId": "option-0"}); err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("OMP permission request was not emitted")
	}
	if err := <-promptDone; err != nil {
		t.Fatal(err)
	}
	if err := session.WaitForFinish(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := session.LastAssistantText(); got != "OMP reply" {
		t.Fatalf("assistant text = %q", got)
	}
	if len(session.PendingPermissions()) != 0 {
		t.Fatal("OMP permission remained pending after response")
	}
	streamed := false
	runningToolStream := false
	completedToolStream := false
	for _, event := range streamEvents {
		if event["type"] == "byspace_stream_timeline" {
			streamed = true
			item, _ := event["item"].(sdk.TimelineItem)
			if item.CallID == "tool-1" && item.Status == "running" {
				runningToolStream = true
			}
			if item.CallID == "tool-1" && item.Status == "completed" {
				completedToolStream = true
			}
		}
	}
	if !streamed {
		t.Fatalf("OMP text delta was not streamed: %+v", streamEvents)
	}
	if !runningToolStream || !completedToolStream {
		t.Fatalf("OMP tool lifecycle states not streamed (running=%t completed=%t): %+v", runningToolStream, completedToolStream, streamEvents)
	}
	toolCompleted := false
	assistantFound := false
	for _, entry := range session.Timeline() {
		if entry.Item.CallID == "tool-1" && entry.Item.Type == "tool_call" && entry.Item.Status == "completed" {
			toolCompleted = true
		}
		if entry.Item.Text == "OMP reply" && entry.Item.Type == "assistant_message" {
			assistantFound = true
		}
	}
	if !assistantFound {
		t.Fatalf("OMP response missing from timeline: %+v", session.Timeline())
	}
	if !toolCompleted {
		t.Fatalf("OMP tool lifecycle did not complete: %+v", session.Timeline())
	}
}

func TestCodexSessionHonorsReadOnlyVerifierTurnParams(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	requireCodexTestCommand(t, exe, []string{"-test.run=^TestProcessExitSubprocessHelper$", "--"})
	capturePath := filepath.Join(t.TempDir(), "codex-requests.jsonl")
	if err := os.WriteFile(capturePath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	requireCodexTestCommand(t, capturePath, nil)
	env := append(os.Environ(),
		processExitHelperEnv+"=codex",
		"BYSPACE_CODEX_CAPTURE_PATH="+capturePath,
	)
	sess, err := startCodexSessionWithArgs(LaunchConfig{
		Provider: "codex", Cwd: t.TempDir(),
		Model:         "gpt-5.4",
		ModeID:        "full-access",
		Env:           env,
		FeatureValues: map[string]any{"plan_mode": true},
		ProviderOptions: map[string]any{
			"sandbox_mode":    "read-only",
			"approval_policy": "never",
		},
	}, exe, []string{"-test.run=^TestProcessExitSubprocessHelper$", "--"})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if err := sess.Prompt(context.Background(), "audit repo", nil); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatal(err)
	}
	var threadStartParams, turnStartParams map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var req map[string]any
		if json.Unmarshal([]byte(line), &req) != nil {
			continue
		}
		params, _ := req["params"].(map[string]any)
		switch req["method"] {
		case "thread/start":
			threadStartParams = params
		case "turn/start":
			turnStartParams = params
		}
	}
	if threadStartParams == nil || turnStartParams == nil {
		t.Fatalf("missing thread/start (%v) or turn/start (%v)", threadStartParams, turnStartParams)
	}
	threadCfg, _ := threadStartParams["config"].(map[string]any)
	if threadCfg["sandbox_mode"] != "read-only" || threadCfg["approval_policy"] != "never" {
		t.Fatalf("thread/start config = %#v, want read-only + never", threadCfg)
	}
	sandboxPolicy, _ := turnStartParams["sandboxPolicy"].(map[string]any)
	if sandboxPolicy["type"] != "readOnly" {
		t.Fatalf("turn/start sandboxPolicy = %#v, want readOnly", sandboxPolicy)
	}
	if _, hasApprovalPolicy := turnStartParams["approvalPolicy"]; hasApprovalPolicy {
		t.Fatalf("turn/start approvalPolicy = %v, want omitted when pinned in providerOptions", turnStartParams["approvalPolicy"])
	}
	turnCfg, _ := turnStartParams["config"].(map[string]any)
	if turnCfg["sandbox_mode"] != "read-only" || turnCfg["approval_policy"] != "never" {
		t.Fatalf("turn/start config = %#v, want read-only + never", turnCfg)
	}
	collab, _ := turnStartParams["collaborationMode"].(map[string]any)
	if collab["mode"] != "plan" {
		t.Fatalf("turn/start collaborationMode = %#v, want plan", collab)
	}
}

func TestACPProcessExitAndCloseSuppression(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("unexpected_death_emits_process_exit_after_unlock", func(t *testing.T) {
		env := append(os.Environ(), "BYSPACE_PROVIDER_HELPER=acp-conformance")
		sess, err := StartACPSession(LaunchConfig{Provider: "acp-test", Cwd: t.TempDir(), Env: env}, ProviderSpec{ID: "acp-test", Binary: exe}, exe)
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()

		events := make(chan map[string]any, 8)
		statusInCallback := make(chan string, 1)
		sess.OnEvent(func(ev map[string]any) {
			if ev["type"] == "process_exit" {
				statusInCallback <- sess.Status()
				_ = sess.Close()
			}
			events <- ev
		})

		if err := sess.cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}

		ev := waitForProcessExitEvent(t, events, 3*time.Second)
		errText, _ := ev["error"].(string)
		if !strings.Contains(errText, "acp process exited") {
			t.Fatalf("process_exit error = %q", errText)
		}
		if got := <-statusInCallback; got != "closed" {
			t.Fatalf("status inside callback = %q, want closed", got)
		}
		if sess.Status() != "closed" {
			t.Fatalf("Status() = %q, want closed", sess.Status())
		}
		if !strings.Contains(sess.LastError(), "acp process exited") {
			t.Fatalf("LastError() = %q", sess.LastError())
		}
	})

	t.Run("unexpected_eof_mid_turn_preserves_closed_status", func(t *testing.T) {
		r, w := io.Pipe()
		inR, inW := io.Pipe()
		defer inR.Close()
		defer inW.Close()

		s := &ACPSession{
			provider:           "acp-test",
			sessionID:          "sess-1",
			stdin:              inW,
			pending:            make(map[int64]chan map[string]any),
			status:             "idle",
			activeTextIdx:      -1,
			activeThinkIdx:     -1,
			activeUserTextIdx:  -1,
			toolIndexByID:      make(map[string]int),
			pendingPermissions: make(map[string]map[string]any),
			permissionRPCIDs:   make(map[string]any),
			eventSubscribers:   make(map[int]func(map[string]any)),
		}
		s.frames = sdk.NewStreamFrames(s.flushFramesOnTimer)

		readDone := make(chan struct{})
		go func() {
			defer close(readDone)
			s.readLoop(r)
		}()

		events := make(chan map[string]any, 16)
		s.OnEvent(func(ev map[string]any) { events <- ev })

		go func() { _, _ = io.Copy(io.Discard, inR) }()

		if err := s.Prompt(context.Background(), "hi", nil); err != nil {
			t.Fatal(err)
		}
		waitDone := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			waitDone <- s.WaitForFinish(ctx)
		}()

		deadline := time.Now().Add(2 * time.Second)
		for {
			s.mu.Lock()
			hasPending := len(s.pending) > 0
			s.mu.Unlock()
			if hasPending {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("pending session/prompt RPC did not register")
			}
			time.Sleep(5 * time.Millisecond)
		}
		_ = w.Close()

		<-readDone
		waitForProcessExitEvent(t, events, 3*time.Second)
		select {
		case waitErr := <-waitDone:
			if waitErr == nil {
				t.Fatal("WaitForFinish returned nil after unexpected ACP EOF")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("WaitForFinish remained blocked")
		}
		time.Sleep(30 * time.Millisecond)
		if s.Status() != "closed" {
			t.Fatalf("Status() = %q, want closed", s.Status())
		}
	})

	t.Run("intentional_close_suppresses_process_exit", func(t *testing.T) {
		env := append(os.Environ(), "BYSPACE_PROVIDER_HELPER=acp-conformance")
		sess, err := StartACPSession(LaunchConfig{Provider: "acp-test", Cwd: t.TempDir(), Env: env}, ProviderSpec{ID: "acp-test", Binary: exe}, exe)
		if err != nil {
			t.Fatal(err)
		}
		events := make(chan map[string]any, 8)
		sess.OnEvent(func(ev map[string]any) { events <- ev })

		if err := sess.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-sess.process.Done:
		case <-time.After(3 * time.Second):
			t.Fatal("ACP process did not exit on Close")
		}
		assertNoProcessExitEvent(t, events, 150*time.Millisecond)
		if sess.Status() != "closed" {
			t.Fatalf("Status() = %q, want closed", sess.Status())
		}
	})
}

func TestOpenCodeProcessExitAndShutdownSuppression(t *testing.T) {
	helperArgs := []string{"-test.run=^TestProcessExitSubprocessHelper$", "--"}
	exe := verifiedOpenCodeFixtureCommand(t, helperArgs)

	t.Run("unexpected_server_death_notifies_attached_sessions", func(t *testing.T) {
		pool := NewOpenCodePool(t.TempDir(), exe, helperArgs)
		pool.SetEnv(map[string]string{processExitHelperEnv: "opencode"})
		t.Cleanup(pool.Shutdown)

		server, err := pool.Acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}

		sess1, err := newHTTPOpenCodeSessionForVersion(LaunchConfig{Cwd: t.TempDir()}, server.URL, server.Version, server.password)
		if err != nil {
			t.Fatal(err)
		}
		sess1.attachServer(server)
		defer sess1.Close()

		sess2, err := newHTTPOpenCodeSessionForVersion(LaunchConfig{Cwd: t.TempDir()}, server.URL, server.Version, server.password)
		if err != nil {
			t.Fatal(err)
		}
		sess2.attachServer(server)
		defer sess2.Close()

		oldSessionID := sess2.sessionID
		events := make(chan map[string]any, 8)
		sess2.OnEvent(func(ev map[string]any) { events <- ev })
		if err := server.process.root.Kill(); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			sess2.mu.Lock()
			recovered := sess2.baseURL != server.URL && sess2.sessionID == oldSessionID && sess2.status != "closed"
			sess2.mu.Unlock()
			if recovered {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("session did not reconnect to replacement OpenCode server")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if sess1.Status() == "closed" || sess2.Status() == "closed" {
			t.Fatal("server replacement closed an existing session")
		}
		assertNoProcessExitEvent(t, events, 100*time.Millisecond)

		nextServer, err := pool.Acquire(context.Background())
		if err != nil {
			t.Fatalf("Acquire after crash failed: %v", err)
		}
		if nextServer == server || nextServer.generation <= server.generation {
			t.Fatalf("pool returned dead server %+v instead of replacement %+v", server, nextServer)
		}
	})

	t.Run("intentional_pool_shutdown_suppresses_process_exit", func(t *testing.T) {
		pool := NewOpenCodePool(t.TempDir(), exe, helperArgs)
		pool.SetEnv(map[string]string{processExitHelperEnv: "opencode"})
		t.Cleanup(pool.Shutdown)

		server, err := pool.Acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		sess, err := newHTTPOpenCodeSessionForVersion(LaunchConfig{Cwd: t.TempDir()}, server.URL, server.Version, server.password)
		if err != nil {
			t.Fatal(err)
		}
		sess.attachServer(server)
		defer sess.Close()

		events := make(chan map[string]any, 8)
		sess.OnEvent(func(ev map[string]any) { events <- ev })

		pool.Shutdown()
		assertNoProcessExitEvent(t, events, 250*time.Millisecond)
	})

	t.Run("intentional_session_close_detaches_and_suppresses_process_exit", func(t *testing.T) {
		defer ShutdownOpenCodePool()
		homeDir := t.TempDir()
		env := append(os.Environ(), processExitHelperEnv+"=opencode")

		managed1, err := startOpenCodeSessionWithArgs(LaunchConfig{
			Provider: "opencode", Cwd: t.TempDir(),
			HomeDir: homeDir,
			Env:     env,
		}, exe, helperArgs)
		if err != nil {
			t.Fatal(err)
		}
		sess1 := managed1.(*OpenCodeSession)

		managed2, err := startOpenCodeSessionWithArgs(LaunchConfig{
			Provider: "opencode", Cwd: t.TempDir(),
			HomeDir: homeDir,
			Env:     env,
		}, exe, helperArgs)
		if err != nil {
			t.Fatal(err)
		}
		sess2 := managed2.(*OpenCodeSession)
		defer sess2.Close()

		events1 := make(chan map[string]any, 8)
		sess1.OnEvent(func(ev map[string]any) { events1 <- ev })
		events2 := make(chan map[string]any, 8)
		sess2.OnEvent(func(ev map[string]any) { events2 <- ev })

		if err := sess1.Close(); err != nil {
			t.Fatal(err)
		}
		if sess1.Status() != "closed" {
			t.Fatalf("sess1.Status() = %q, want closed", sess1.Status())
		}
		if err := sess1.WaitForFinish(context.Background()); err != nil {
			t.Fatalf("intentional session close late wait: %v", err)
		}

		pool := sharedOpenCodePool(homeDir, exe, helperArgs, openCodePoolEnv(env))
		pool.mu.Lock()
		srv := pool.current
		pool.mu.Unlock()
		if srv == nil || srv.process == nil || srv.process.root == nil {
			t.Fatalf("expected live shared OpenCodeServer, got %+v", srv)
		}
		if err := srv.process.root.Kill(); err != nil {
			t.Fatal(err)
		}

		deadline := time.Now().Add(5 * time.Second)
		for sess2.Status() == "closed" || sess2.baseURL == srv.URL {
			if time.Now().After(deadline) {
				t.Fatal("remaining session did not recover after sibling close")
			}
			time.Sleep(10 * time.Millisecond)
		}
		assertNoProcessExitEvent(t, events1, 200*time.Millisecond)
		assertNoProcessExitEvent(t, events2, 200*time.Millisecond)
	})
}
