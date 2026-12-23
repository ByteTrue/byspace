package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

// This peer rejects native flags and logs the actual ACP requests. A native
// file reader cannot satisfy the positive list/load/transcript assertions.
func TestConfiguredACPHistoryPeer(t *testing.T) {
	if os.Getenv("BYSPACE_ACP_HISTORY_PEER") != "1" {
		return
	}
	if os.Getenv("BYSPACE_ACP_HISTORY_SCOPE") != "configured" || os.Getenv("BYSPACE_ACP_HISTORY_REMOVED") != "" {
		fmt.Fprintln(os.Stderr, "ACP history inherited the wrong environment")
		os.Exit(9)
	}
	expected := []string{"-test.run=^TestConfiguredACPHistoryPeer$", "--", "configured-acp", " argument with spaces "}
	if slices.Equal(os.Args[1:], append(slices.Clone(expected), "--version")) {
		fmt.Println("1.0.0")
		os.Exit(0)
	}
	if !slices.Equal(os.Args[1:], expected) {
		fmt.Fprintf(os.Stderr, "unexpected argv: %q", os.Args[1:])
		os.Exit(3)
	}
	log, err := os.OpenFile(os.Getenv("BYSPACE_ACP_HISTORY_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(4)
	}
	defer log.Close()
	handle, cwd := os.Getenv("BYSPACE_ACP_HISTORY_HANDLE"), os.Getenv("BYSPACE_ACP_HISTORY_CWD")
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var request struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			os.Exit(5)
		}
		if _, err := log.Write(append(slices.Clone(scanner.Bytes()), '\n')); err != nil {
			os.Exit(6)
		}
		var result any = map[string]any{}
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true, "sessionCapabilities": map[string]any{"list": map[string]any{}, "close": true}}}
		case "session/list":
			if request.Params["cwd"] != cwd {
				os.Exit(7)
			}
			result = map[string]any{"sessions": []any{map[string]any{"sessionId": handle, "cwd": cwd, "title": "ACP selected history", "updatedAt": "2026-02-03T04:05:06Z"}}}
		case "session/load":
			if request.Params["sessionId"] != handle || request.Params["cwd"] != cwd {
				os.Exit(8)
			}
			for _, message := range []struct{ kind, text string }{{"user_message_chunk", "ACP-only prompt"}, {"agent_message_chunk", "ACP-only answer"}} {
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": handle, "update": map[string]any{"sessionUpdate": message.kind, "content": map[string]any{"type": "text", "text": message.text}}}})
			}
			result = map[string]any{"models": map[string]any{"currentModelId": "fixture-model", "availableModels": []any{map[string]any{"modelId": "fixture-model", "name": "Fixture model"}}}, "modes": map[string]any{"currentModeId": "agent", "availableModes": []any{map[string]any{"id": "agent", "name": "Agent"}}}}
		case "session/set_model":
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32602, "message": "fixture rejects override"}})
			continue
		case "session/new":
			result = map[string]any{"sessionId": "catalog-only"}
		}
		if request.ID != nil {
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
		}
	}
	os.Exit(0)
}

func TestSameIDACPHistoryNeverReadsNativeFiles(t *testing.T) {
	noAmbient := providerfixture.InstallSentinels(t)
	// The explicit commands win; a guessed bare native command still reaches the
	// sentinel PATH rather than an installed CLI.
	t.Setenv("PI_COMMAND", "")
	t.Setenv("CLAUDE_COMMAND", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, ".pi", "agent"))
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("BYSPACE_ACP_HISTORY_SCOPE", "ambient")
	t.Setenv("BYSPACE_ACP_HISTORY_REMOVED", "ambient")
	for _, id := range []string{"pi", "claude"} {
		t.Run(id, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			cwd := t.TempDir()
			nativeDir := t.TempDir()
			srv.piSessionDir = nativeDir
			writeRepoFile(t, nativeDir, "native-only.jsonl", `{"type":"session","version":3,"id":"native-only","cwd":`+string(mustJSONServer(t, cwd))+`}`+"\n"+`{"type":"message","message":{"role":"user","content":"NATIVE DECOY"}}`+"\n")
			writeRepoFile(t, filepath.Join(home, ".claude", "projects", "decoy"), "native-only.jsonl", `{"type":"user","sessionId":"native-only","cwd":`+string(mustJSONServer(t, cwd))+`,"message":{"role":"user","content":"NATIVE DECOY"}}`+"\n")
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(t.TempDir(), "wire.jsonl")
			handle := "opaque-" + id + ".jsonl"
			config := map[string]any{"enabled": true, "extends": "acp", "label": "Configured " + id, "command": []any{executable, "-test.run=^TestConfiguredACPHistoryPeer$", "--", "configured-acp", " argument with spaces "}, "env": map[string]any{"BYSPACE_ACP_HISTORY_PEER": "1", "BYSPACE_ACP_HISTORY_LOG": log, "BYSPACE_ACP_HISTORY_HANDLE": handle, "BYSPACE_ACP_HISTORY_CWD": cwd, "BYSPACE_ACP_HISTORY_SCOPE": "configured"}, "unsetEnv": []any{"BYSPACE_ACP_HISTORY_REMOVED"}}
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{id: config}}); err != nil {
				t.Fatal(err)
			}
			response := sessionListPayload(t, srv, map[string]any{"providers": []string{id}, "cwd": cwd})
			entries := response["entries"].([]any)
			if len(entries) != 1 || len(response["providerErrors"].([]any)) != 0 {
				t.Fatalf("list = %#v", response)
			}
			row := entries[0].(map[string]any)
			if row["providerId"] != id || row["providerLabel"] != "Configured "+id || row["providerHandleId"] != handle || row["firstPromptPreview"] != "ACP-only prompt" {
				t.Fatalf("ACP list = %#v", row)
			}
			sink := &recordingSink{}
			raw := mustJSONServer(t, map[string]any{"providerId": id, "providerHandleId": handle, "cwd": cwd})
			srv.handleImportAgent(context.Background(), sink, raw)
			status := decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
			if status["status"] != "agent_resumed" {
				t.Fatalf("import = %#v", status)
			}
			agentID := stringField(status, "agentId")
			record, err := srv.store.GetAgent(agentID)
			if err != nil || record == nil || record.Provider != id || record.Persistence == nil || record.Persistence.NativeHandle != handle || record.Persistence.SessionID != handle {
				t.Fatalf("identity = %#v, %v", record, err)
			}
			runtime, err := srv.ensureAgentLoaded(agentID)
			if err != nil {
				t.Fatal(err)
			}
			timeline := runtime.session.Timeline()
			if len(timeline) != 2 || timeline[0].Item.Text != "ACP-only prompt" || timeline[1].Item.Text != "ACP-only answer" {
				t.Fatalf("imported native decoy or lost ACP history: %#v", timeline)
			}
			if err := srv.detachAndCloseRuntime(agentID, runtime); err != nil {
				t.Fatal(err)
			}
			if _, err := srv.ensureAgentLoaded(agentID); err != nil {
				t.Fatal(err)
			}
			wire, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			methods := map[string]int{}
			for _, line := range strings.Split(strings.TrimSpace(string(wire)), "\n") {
				var request struct {
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				if err := json.Unmarshal([]byte(line), &request); err != nil {
					t.Fatal(err)
				}
				methods[request.Method]++
				if request.Method == "session/load" && request.Params["sessionId"] != handle {
					t.Fatalf("wrong ACP load: %s", line)
				}
			}
			if methods["session/list"] != 1 || methods["session/load"] != 3 {
				t.Fatalf("ACP list/import/reload wire = %#v\n%s", methods, wire)
			}
			// A rejected override on an archived same-ID ACP owner must not leave its
			// successfully loaded runtime visible or strip its opaque .jsonl handle.
			archivedAt := "2026-02-03T04:05:06Z"
			record.ArchivedAt = &archivedAt
			record.LastStatus = "closed"
			if err := srv.store.UpsertAgent(*record); err != nil {
				t.Fatal(err)
			}
			srv.mu.Lock()
			active := srv.agents[agentID]
			srv.mu.Unlock()
			if err := srv.detachAndCloseRuntime(agentID, active); err != nil {
				t.Fatal(err)
			}
			sink = &recordingSink{}
			srv.handleImportAgent(context.Background(), sink, mustJSONServer(t, map[string]any{"providerId": id, "providerHandleId": handle, "cwd": cwd, "overrides": map[string]any{"model": "rejected"}}))
			status = decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
			if status["status"] != "agent_create_failed" {
				t.Fatalf("override = %#v", status)
			}
			records, err := srv.store.ListAgents()
			if err != nil || len(records) != 1 || records[0].ID != agentID || records[0].ArchivedAt == nil || records[0].Persistence.NativeHandle != handle {
				t.Fatalf("rollback = %#v, %v", records, err)
			}
			if _, err := srv.ensureAgentLoaded(agentID); err == nil {
				t.Fatal("failed archived import left a runtime")
			}
			beforeDisabled, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{id: map[string]any{"enabled": false}}}); err != nil {
				t.Fatal(err)
			}
			disabled := sessionListPayload(t, srv, map[string]any{"providers": []string{id}, "cwd": cwd})
			if len(disabled["entries"].([]any)) != 0 || len(disabled["providerErrors"].([]any)) != 1 {
				t.Fatalf("disabled explicit ACP listed history: %#v", disabled)
			}
			sink = &recordingSink{}
			srv.handleImportAgent(context.Background(), sink, raw)
			if status := decodeSinkStatus(t, sink.texts[len(sink.texts)-1]); status["status"] != "agent_create_failed" {
				t.Fatalf("disabled import = %#v", status)
			}
			if _, err := srv.startOrGetPiAgent(records[0]); err == nil {
				t.Fatal("disabled explicit ACP resumed")
			}
			afterDisabled, err := os.ReadFile(log)
			if err != nil || string(beforeDisabled) != string(afterDisabled) {
				t.Fatalf("disabled provider started its ACP peer: %v", err)
			}
			if err := srv.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
	noAmbient()
}

func TestHistoryRootsUnsetNeverReinheritAmbientHome(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, ".pi", "agent"))
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	writeRepoFile(t, filepath.Join(home, ".claude", "projects", "sentinel"), "native-home-only.jsonl", `{"type":"user","sessionId":"native-home-only","cwd":`+string(mustJSONServer(t, cwd))+`,"message":{"role":"user","content":"ambient history sentinel"}}`+"\n")
	writeRepoFile(t, filepath.Join(home, ".pi", "agent", "sessions"), "native-home-only.jsonl", `{"type":"session","version":3,"id":"native-home-only","cwd":`+string(mustJSONServer(t, cwd))+`}`+"\n"+`{"type":"message","message":{"role":"user","content":"ambient history sentinel"}}`+"\n")
	for _, base := range []string{"pi", "claude"} {
		t.Run(base, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			id := "no-roots-" + base
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			command := []string{executable, "-test.run=^TestStubFactoryPeer$", "--", "stub-factory", " argument with spaces "}
			if err := validateControlledFactoryCommand(command); err != nil {
				t.Fatal(err)
			}
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{id: map[string]any{"enabled": true, "extends": base, "command": command, "unsetEnv": []any{"HOME", "USERPROFILE", "CLAUDE_CONFIG_DIR", "PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR"}}}}); err != nil {
				t.Fatal(err)
			}
			listed := sessionListPayload(t, srv, map[string]any{"providers": []string{id}, "cwd": cwd})
			if len(listed["entries"].([]any)) != 0 || len(listed["providerErrors"].([]any)) != 1 {
				t.Fatalf("removed history roots were re-inherited: %#v", listed)
			}
			if base == "claude" {
				launched := false
				srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
					launched = true
					return &idleStubSession{}, nil
				}
				sink := &recordingSink{}
				srv.handleImportAgent(context.Background(), sink, mustJSONServer(t, map[string]any{"providerId": id, "providerHandleId": "native-home-only", "cwd": cwd}))
				if status := decodeSinkStatus(t, sink.texts[len(sink.texts)-1]); status["status"] != "agent_create_failed" || launched {
					t.Fatalf("import entered removed ambient history: %#v, launched=%v", status, launched)
				}
			}
			configuredKey, configuredRoot := "CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude")
			if base == "pi" {
				configuredKey, configuredRoot = "PI_CODING_AGENT_DIR", filepath.Join(home, ".pi", "agent")
			}
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{id: map[string]any{"env": map[string]any{configuredKey: configuredRoot}}}}); err != nil {
				t.Fatal(err)
			}
			listed = sessionListPayload(t, srv, map[string]any{"providers": []string{id}, "cwd": cwd})
			if len(listed["entries"].([]any)) != 1 || len(listed["providerErrors"].([]any)) != 0 {
				t.Fatalf("explicit history root did not override removals: %#v", listed)
			}
		})
	}
}

func TestDerivedHistoryUsesEffectiveBaseRoots(t *testing.T) {
	for _, base := range []string{"pi", "claude"} {
		t.Run(base, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			cwd, root := t.TempDir(), t.TempDir()
			id := "inherited-" + base
			rootKey, handle := "CLAUDE_CONFIG_DIR", "inherited-session"
			if base == "pi" {
				rootKey = "PI_CODING_AGENT_SESSION_DIR"
				handle = filepath.Join(root, "session.jsonl")
				writeRepoFile(t, root, "session.jsonl", `{"type":"session","version":3,"id":"inherited-session","cwd":`+string(mustJSONServer(t, cwd))+`}`+"\n"+`{"type":"message","message":{"role":"user","content":"configured base history"}}`+"\n")
			} else {
				writeRepoFile(t, filepath.Join(root, "projects", "fixture"), "inherited-session.jsonl", `{"type":"user","sessionId":"inherited-session","cwd":`+string(mustJSONServer(t, cwd))+`,"message":{"role":"user","content":"configured base history"}}`+"\n")
			}
			_, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
				base: map[string]any{"enabled": false, "command": []any{filepath.Join(root, "missing-native")}, "env": map[string]any{rootKey: root}},
				id:   map[string]any{"extends": base, "label": "Inherited history", "unsetEnv": []any{"HOME", "USERPROFILE", "PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR", "CLAUDE_CONFIG_DIR"}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			listed := sessionListPayload(t, srv, map[string]any{"providers": []string{id}, "cwd": cwd})
			rows := listed["entries"].([]any)
			if len(rows) != 1 || len(listed["providerErrors"].([]any)) != 0 {
				t.Fatalf("effective history = %#v", listed)
			}
			row := rows[0].(map[string]any)
			if row["providerId"] != id || row["providerLabel"] != "Inherited history" || row["providerHandleId"] != handle {
				t.Fatalf("effective identity = %#v", row)
			}
		})
	}
}

func TestClaudePathImportPersistsNativeIDAndDeduplicates(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	cwd, root := t.TempDir(), t.TempDir()
	file := filepath.Join(root, "projects", "project", "alias.jsonl")
	writeRepoFile(t, filepath.Dir(file), filepath.Base(file), `{"type":"user","sessionId":"native-claude-id","cwd":`+string(mustJSONServer(t, cwd))+`,"message":{"role":"user","content":"native import"}}`+"\n")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := []string{executable, "-test.run=^TestStubFactoryPeer$", "--", "stub-factory", " argument with spaces "}
	if err := validateControlledFactoryCommand(command); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"work-claude": map[string]any{"enabled": true, "extends": "claude", "command": command, "unsetEnv": []any{"HOME", "USERPROFILE", "CLAUDE_CONFIG_DIR"}}}}); err != nil {
		t.Fatal(err)
	}
	var launched []string
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		launched = append(launched, cfg.SessionHandle)
		return &importHistorySession{idleStubSession: &idleStubSession{}}, nil
	}
	raw := mustJSONServer(t, map[string]any{"providerId": "work-claude", "providerHandleId": file, "cwd": cwd})
	sink := &recordingSink{}
	srv.handleImportAgent(context.Background(), sink, raw)
	status := decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
	if status["status"] != "agent_resumed" {
		t.Fatalf("import = %#v", status)
	}
	agentID := stringField(status, "agentId")
	rec, err := srv.store.GetAgent(agentID)
	if err != nil || rec == nil || rec.Persistence == nil || rec.Persistence.NativeHandle != "native-claude-id" || rec.Persistence.SessionID != "native-claude-id" || !slices.Equal(launched, []string{"native-claude-id"}) {
		t.Fatalf("path leaked into native identity: %#v; launched=%q; err=%v", rec, launched, err)
	}
	sink = &recordingSink{}
	srv.handleImportAgent(context.Background(), sink, raw)
	if status := decodeSinkStatus(t, sink.texts[len(sink.texts)-1]); status["status"] != "agent_create_failed" || !strings.Contains(stringField(status, "error"), "already imported") {
		t.Fatalf("path duplicate = %#v", status)
	}
	records, _ := srv.store.ListAgents()
	if len(records) != 1 || len(launched) != 1 {
		t.Fatalf("duplicate records=%#v launches=%q", records, launched)
	}
	missingID := filepath.Join(root, "missing-id.jsonl")
	writeRepoFile(t, root, filepath.Base(missingID), `{"type":"user","cwd":`+string(mustJSONServer(t, cwd))+`,"message":{"role":"user","content":"no native ID"}}`+"\n")
	sink = &recordingSink{}
	srv.handleImportAgent(context.Background(), sink, mustJSONServer(t, map[string]any{"providerId": "work-claude", "providerHandleId": missingID, "cwd": cwd}))
	status = decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
	if status["status"] != "agent_create_failed" || len(launched) != 1 {
		t.Fatalf("missing native ID launched a guessed session: %#v, launches=%q", status, launched)
	}
}
