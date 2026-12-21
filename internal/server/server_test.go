package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/ByteTrue/byspace/internal/terminal"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/e2ee"
	"github.com/ByteTrue/byspace/internal/relay"
)

func writeFakePiScript(t *testing.T, dir string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("spawns /bin/sh")
	}
	scriptPath := filepath.Join(dir, "fake-pi.sh")
	script := `#!/bin/sh
while read line; do
  req_id=$(echo "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
  [ -z "$req_id" ] && req_id="req_1"
  case "$line" in
    *'"type":"get_state"'*)
      echo "{\"type\":\"response\",\"id\":\"$req_id\",\"command\":\"get_state\",\"success\":true,\"data\":{\"sessionId\":\"sess_fake_1\",\"sessionFile\":\"$0.jsonl\",\"thinkingLevel\":\"medium\",\"isStreaming\":false,\"isCompacting\":false,\"messageCount\":0,\"pendingMessageCount\":0}}"
      ;;
    *'"type":"get_available_models"'*)
      echo "{\"type\":\"response\",\"id\":\"$req_id\",\"command\":\"get_available_models\",\"success\":true,\"data\":{\"models\":[{\"provider\":\"anthropic\",\"id\":\"claude-sonnet-4-5\",\"name\":\"Claude Sonnet 4.5\",\"reasoning\":true}]}}"
      ;;
    *'"type":"get_commands"'*)
      echo "{\"type\":\"response\",\"id\":\"$req_id\",\"command\":\"get_commands\",\"success\":true,\"data\":{\"commands\":[{\"name\":\"compact\",\"source\":\"prompt\"}]}}"
      ;;
    *'"type":"set_model"'*)
      echo "{\"type\":\"response\",\"id\":\"$req_id\",\"command\":\"set_model\",\"success\":true,\"data\":{\"provider\":\"anthropic\",\"id\":\"claude-sonnet-4-5\"}}"
      ;;
    *'"type":"set_thinking_level"'*)
      echo "{\"type\":\"response\",\"id\":\"$req_id\",\"command\":\"set_thinking_level\",\"success\":true,\"data\":{}}"
      ;;
    *'"type":"prompt"'*)
      echo "{\"type\":\"response\",\"id\":\"$req_id\",\"command\":\"prompt\",\"success\":true,\"data\":{\"agentInvoked\":true}}"
      echo '{"type":"agent_start"}'
      echo '{"type":"turn_start"}'
      echo '{"type":"message_start","message":{"role":"assistant","content":[]}}'
      echo '{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","delta":"Thinking in Pi..."}}'
      echo '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"Pi reply from Go daemon!"}}'
      echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Pi reply from Go daemon!"}]}}'
      echo '{"type":"agent_end","willRetry":false}'
      echo '{"type":"agent_settled"}'
      ;;
  esac
done
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return scriptPath
}

func mustBase64(t *testing.T, raw []byte) []byte {
	t.Helper()
	decoded, err := base64.StdEncoding.DecodeString(string(raw))
	if err != nil {
		t.Fatalf("not base64: %s", raw)
	}
	return decoded
}

// matchSessionFrame decodes one session frame and reports whether it carries wantType with payload
// status wantStatus (empty matches any), returning that payload.
func matchSessionFrame(data []byte, wantType string, wantStatus string) (map[string]any, bool) {
	var env struct {
		Type    string `json:"type"`
		Message struct {
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal(data, &env); err != nil || env.Type != "session" || env.Message.Type != wantType {
		return nil, false
	}
	if wantStatus != "" {
		st, _ := env.Message.Payload["status"].(string)
		if st != wantStatus {
			return nil, false
		}
	}
	return env.Message.Payload, true
}

// readUntilSessionType reads frames until a session message of wantType with payload status wantStatus
// (empty matches any) arrives. Any other frame is skipped: the daemon can push a message, such as a
// provider catalog snapshot, between a request and its reply.
func readUntilSessionType(t *testing.T, ctx context.Context, ws *websocket.Conn, wantType string, wantStatus string) map[string]any {
	t.Helper()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read waiting for %s(%s): %v", wantType, wantStatus, err)
		}
		if payload, ok := matchSessionFrame(data, wantType, wantStatus); ok {
			return payload
		}
	}
}

// readEncryptedUntilSessionType is readUntilSessionType for an E2EE socket, where every frame is base64
// ciphertext under sharedKey.
func readEncryptedUntilSessionType(t *testing.T, ctx context.Context, ws *websocket.Conn, sharedKey e2ee.SharedKey, wantType string, wantStatus string) map[string]any {
	t.Helper()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read waiting for %s(%s): %v", wantType, wantStatus, err)
		}
		plain, err := e2ee.Decrypt(sharedKey, mustBase64(t, data))
		if err != nil {
			t.Fatalf("decrypt frame waiting for %s(%s): %v", wantType, wantStatus, err)
		}
		if payload, ok := matchSessionFrame(plain, wantType, wantStatus); ok {
			return payload
		}
	}
}

func TestMatchSessionFrame(t *testing.T) {
	serverInfo := []byte(`{"type":"session","message":{"type":"status","payload":{"status":"server_info","serverId":"srv_1"}}}`)
	push := []byte(`{"type":"session","message":{"type":"providers_snapshot_update","payload":{"snapshotHash":"psh_1"}}}`)
	notSession := []byte(`{"type":"relay","message":{"type":"status","payload":{"status":"server_info"}}}`)

	for name, frame := range map[string][]byte{"a push": push, "a non-session frame": notSession} {
		if _, ok := matchSessionFrame(frame, "status", "server_info"); ok {
			t.Fatalf("%s must not match a server_info frame", name)
		}
	}
	if _, ok := matchSessionFrame(serverInfo, "status", "server_ready"); ok {
		t.Fatal("another status must not match")
	}
	if payload, ok := matchSessionFrame(serverInfo, "status", "server_info"); !ok || payload["serverId"] != "srv_1" {
		t.Fatalf("expected the server_info payload, got %+v (ok=%v)", payload, ok)
	}
	if payload, ok := matchSessionFrame(push, "providers_snapshot_update", ""); !ok || payload["snapshotHash"] != "psh_1" {
		t.Fatalf("expected the push payload, got %+v (ok=%v)", payload, ok)
	}
}

func TestReadEncryptedUntilSessionTypeSkipsPushes(t *testing.T) {
	keyPair, err := e2ee.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	sharedKey, err := e2ee.DeriveSharedKey(keyPair.SecretKey, keyPair.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	encrypt := func(plain string) string {
		cipher, err := e2ee.Encrypt(sharedKey, []byte(plain))
		if err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(cipher)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		// A provider catalog push lands before the reply to the hello.
		frames := []string{
			encrypt(`{"type":"session","message":{"type":"providers_snapshot_update","payload":{"snapshotHash":"psh_1"}}}`),
			encrypt(`{"type":"session","message":{"type":"status","payload":{"status":"server_info","serverId":"srv_1"}}}`),
		}
		for _, frame := range frames {
			if err := ws.Write(r.Context(), websocket.MessageText, []byte(frame)); err != nil {
				return
			}
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()

	payload := readEncryptedUntilSessionType(t, ctx, ws, sharedKey, "status", "server_info")
	if payload["serverId"] != "srv_1" {
		t.Fatalf("expected the server_info payload, got %+v", payload)
	}
}

func TestServerDirectWebSocketAndPiAgentLifecycle(t *testing.T) {
	tmp := t.TempDir()
	fakePi := writeFakePiScript(t, tmp)
	workDir := filepath.Join(tmp, "project-a")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir:   filepath.Join(tmp, "home"),
		Version:   "0.20.2-test",
		PiCommand: fakePi,
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()

	// 1. Send hello -> receive server_info
	hello := `{"type":"hello","connectionId":"cli_test","protocolVersion":1}`
	if err := ws.Write(ctx, websocket.MessageText, []byte(hello)); err != nil {
		t.Fatal(err)
	}
	info := readUntilSessionType(t, ctx, ws, "status", "server_info")
	if info["serverId"] != srv.ServerID() {
		t.Fatalf("unexpected serverId: %+v", info)
	}

	// 2. Create Pi agent with initialPrompt
	createReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":          "create_agent_request",
			"requestId":     "req_create_1",
			"initialPrompt": "Hello Pi",
			"config": map[string]any{
				"provider": "pi",
				"cwd":      workDir,
			},
		},
	})
	if err := ws.Write(ctx, websocket.MessageText, createReq); err != nil {
		t.Fatal(err)
	}
	created := readUntilSessionType(t, ctx, ws, "status", "agent_created")
	agentID, _ := created["agentId"].(string)
	if !guidPattern.MatchString(agentID) {
		t.Fatalf("expected a UUID agent id, got %q", agentID)
	}

	// 3. Wait for Pi turn finish
	waitReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":      "wait_for_finish_request",
			"requestId": "req_wait_1",
			"agentId":   agentID,
			"timeoutMs": 3000,
		},
	})
	if err := ws.Write(ctx, websocket.MessageText, waitReq); err != nil {
		t.Fatal(err)
	}
	waitResp := readUntilSessionType(t, ctx, ws, "wait_for_finish_response", "")
	if waitResp["status"] != "idle" {
		t.Fatalf("expected completed wait_for_finish_response, got %+v", waitResp)
	}
	// WaitForFinishResponseSchema: `final` is the agent snapshot, `lastMessage` the text.
	finalMap, _ := waitResp["final"].(map[string]any)
	if finalMap["id"] == nil || finalMap["provider"] != "pi" {
		t.Fatalf("expected final to be an agent snapshot, got %+v", finalMap)
	}
	if waitResp["lastMessage"] != "Pi reply from Go daemon!" {
		t.Fatalf("unexpected lastMessage: %+v", waitResp["lastMessage"])
	}

	// 4. Fetch timeline
	tlReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":      "fetch_agent_timeline_request",
			"requestId": "req_tl_1",
			"agentId":   agentID,
		},
	})
	if err := ws.Write(ctx, websocket.MessageText, tlReq); err != nil {
		t.Fatal(err)
	}
	tlResp := readUntilSessionType(t, ctx, ws, "fetch_agent_timeline_response", "")
	entries, _ := tlResp["entries"].([]any)
	if len(entries) != 3 {
		t.Fatalf("expected 3 timeline entries (user, reasoning, assistant), got %d: %+v", len(entries), entries)
	}
}

func TestServerOverRelayE2EEHandshake(t *testing.T) {
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir: filepath.Join(tmp, "home"),
		Version: "0.20.2-relay-e2e",
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	relaySrv := relay.NewServer(relay.Options{})
	relayTS := httptest.NewServer(relaySrv)
	defer relayTS.Close()

	relayWSURL := "ws" + strings.TrimPrefix(relayTS.URL, "http") + "/ws"
	// The handshake hashes and verifies the daemon password, which a -race build runs several
	// times slower. This deadline only stops a hang.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	go func() {
		_ = srv.ConnectRelay(ctx, relayWSURL)
	}()
	time.Sleep(40 * time.Millisecond)

	// Connect as remote client through Relay
	cliWS, _, err := websocket.Dial(ctx, relayWSURL+"?serverId="+srv.ServerID()+"&role=client&v=2&connectionId=conn_e2e", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cliWS.CloseNow()

	clientKP, _ := e2ee.GenerateKeyPair()
	daemonPub, _ := e2ee.ImportKey(srv.PublicKeyB64())
	sharedKey, _ := e2ee.DeriveSharedKey(clientKP.SecretKey, daemonPub)

	// Send e2ee_hello
	e2eeHello, _ := json.Marshal(e2ee.HelloMessage{
		Type: "e2ee_hello",
		Key:  e2ee.ExportKey(clientKP.PublicKey),
	})
	if err := cliWS.Write(ctx, websocket.MessageText, e2eeHello); err != nil {
		t.Fatal(err)
	}

	// Expect e2ee_ready
	_, readyRaw, err := cliWS.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var readyMsg e2ee.ReadyMessage
	if err := json.Unmarshal(readyRaw, &readyMsg); err != nil || readyMsg.Type != "e2ee_ready" {
		t.Fatalf("expected e2ee_ready, got %s", string(readyRaw))
	}
	if readyMsg.Challenge != "" {
		echoBody, _ := json.Marshal(map[string]string{"type": "e2ee_challenge", "challenge": readyMsg.Challenge})
		echoCipher, _ := e2ee.Encrypt(sharedKey, echoBody)
		if err := cliWS.Write(ctx, websocket.MessageText, []byte(base64.StdEncoding.EncodeToString(echoCipher))); err != nil {
			t.Fatal(err)
		}
	}

	// A relay connection proves the daemon password inside the channel before hello. The daemon
	// under test has one set; without it the socket is closed and no server_info follows.
	setDaemonPassword(t, srv, "relay-secret")
	proof, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":      "auth.password.submit.request",
			"requestId": "req_pw",
			"password":  "relay-secret",
		},
	})
	cipherProof, _ := e2ee.Encrypt(sharedKey, proof)
	if err := cliWS.Write(ctx, websocket.MessageText, []byte(base64.StdEncoding.EncodeToString(cipherProof))); err != nil {
		t.Fatal(err)
	}
	proofReply := readEncryptedUntilSessionType(t, ctx, cliWS, sharedKey, "auth.password.submit.response", "")
	if ok, _ := proofReply["ok"].(bool); !ok {
		t.Fatalf("password was not accepted: %+v", proofReply)
	}

	// Send encrypted BySpace hello
	plainHello := []byte(`{"type":"hello","connectionId":"remote_mobile","protocolVersion":1}`)
	cipherHello, _ := e2ee.Encrypt(sharedKey, plainHello)
	b64Hello := base64.StdEncoding.EncodeToString(cipherHello)
	if err := cliWS.Write(ctx, websocket.MessageText, []byte(b64Hello)); err != nil {
		t.Fatal(err)
	}

	// Receive encrypted server_info
	info := readEncryptedUntilSessionType(t, ctx, cliWS, sharedKey, "status", "server_info")
	if info["serverId"] != srv.ServerID() {
		t.Fatalf("unexpected server_info: %+v", info)
	}
}

func TestServerFileExplorerPiSessionImportAndTerminalRPC(t *testing.T) {
	// The skills section below saves a selection, which installs into the agent homes under the
	// user's home. Without this redirect the test writes BySpace skills into the developer's real
	// ~/.agents/skills: running the suite is not supposed to change the machine.
	sandboxUserHome(t)
	tmp := t.TempDir()
	fakePi := writeFakePiScript(t, tmp)
	workDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "hello.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	piSessDir := filepath.Join(tmp, "pi-sessions")
	if err := os.MkdirAll(piSessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessFile := filepath.Join(piSessDir, "hist.jsonl")
	jsonlContent := strings.Join([]string{
		`{"type":"session","id":"sess_import_1","cwd":"` + workDir + `","timestamp":"2026-04-20T02:00:00.000Z"}`,
		`{"type":"session_info","name":"Imported Pi Chat"}`,
		`{"type":"message","timestamp":"2026-04-20T02:01:00.000Z","message":{"role":"user","content":"Previous prompt"}}`,
		`{"type":"message","timestamp":"2026-04-20T02:01:05.000Z","message":{"role":"assistant","content":[{"type":"text","text":"Previous answer"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(sessFile, []byte(jsonlContent), 0o600); err != nil {
		t.Fatal(err)
	}

	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir:      filepath.Join(tmp, "home"),
		Version:      "0.20.2-test",
		PiCommand:    fakePi,
		PiSessionDir: piSessDir,
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv)
	defer ts.Close()

	// The step list below waits for a scheduled run to start an agent and settle, so a 5s budget
	// runs out on a loaded runner well before the test does.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()

	_ = ws.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","connectionId":"cli_2","protocolVersion":1}`))
	_ = readUntilSessionType(t, ctx, ws, "status", "server_info")

	// 1. File explorer read file
	feReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":      "file_explorer_request",
			"requestId": "req_fe_1",
			"cwd":       workDir,
			"path":      "hello.go",
			"mode":      "file",
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, feReq)
	feResp := readUntilSessionType(t, ctx, ws, "file_explorer_response", "")
	fileMap, _ := feResp["file"].(map[string]any)
	if fileMap["content"] != "package main\n" {
		t.Fatalf("unexpected file explorer content: %+v", feResp)
	}

	// 2. Discover recent Pi sessions
	recReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":      "fetch_recent_provider_sessions_request",
			"requestId": "req_rec_1",
			"cwd":       workDir,
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, recReq)
	recResp := readUntilSessionType(t, ctx, ws, "fetch_recent_provider_sessions_response", "")
	recEntries, _ := recResp["entries"].([]any)
	if len(recEntries) != 1 {
		t.Fatalf("expected 1 recent Pi session, got %+v", recResp)
	}

	// 3. Import Pi session and verify restored timeline
	impReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":             "import_agent_request",
			"requestId":        "req_imp_1",
			"provider":         "pi",
			"providerHandleId": sessFile,
			"cwd":              workDir,
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, impReq)
	impCreated := readUntilSessionType(t, ctx, ws, "status", "agent_resumed")
	impAgentID, _ := impCreated["agentId"].(string)

	tlReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":      "fetch_agent_timeline_request",
			"requestId": "req_tl_imp",
			"agentId":   impAgentID,
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, tlReq)
	tlResp := readUntilSessionType(t, ctx, ws, "fetch_agent_timeline_response", "")
	tlEntries, _ := tlResp["entries"].([]any)
	if len(tlEntries) != 2 {
		t.Fatalf("expected 2 restored timeline entries, got %d: %+v", len(tlEntries), tlEntries)
	}

	// 4. Probe Pi models via list_provider_models_request
	modReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":      "list_provider_models_request",
			"requestId": "req_mod_1",
			"provider":  "pi",
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, modReq)
	modResp := readUntilSessionType(t, ctx, ws, "list_provider_models_response", "")
	modelsList, _ := modResp["models"].([]any)
	if len(modelsList) != 1 {
		t.Fatalf("expected 1 probed Pi model, got %+v", modResp)
	}

	// 5. Schedule create with runOnCreate -> the schedule clock fires it within a tick, starting a
	// Pi agent and recording the run.
	schedReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":        "schedule/create",
			"requestId":   "req_sched_1",
			"name":        "Heartbeat",
			"prompt":      "Check status",
			"runOnCreate": true,
			"cadence": map[string]any{
				"type":    "every",
				"everyMs": 60000,
			},
			"target": map[string]any{
				"type": "new-agent",
				"config": map[string]any{
					"provider": "pi",
					"cwd":      workDir,
				},
			},
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, schedReq)
	schedResp := readUntilSessionType(t, ctx, ws, "schedule/create/response", "")
	schedObj, _ := schedResp["schedule"].(map[string]any)
	schedID, _ := schedObj["id"].(string)
	if schedID == "" {
		t.Fatalf("expected schedule id in response: %+v", schedResp)
	}

	var logsResp map[string]any
	for attempt := 0; attempt < 100; attempt++ {
		logsReq, _ := json.Marshal(map[string]any{
			"type": "session",
			"message": map[string]any{
				"type":       "schedule/logs",
				"requestId":  fmt.Sprintf("req_sched_logs_%d", attempt),
				"scheduleId": schedID,
			},
		})
		_ = ws.Write(ctx, websocket.MessageText, logsReq)
		logsResp = readUntilSessionType(t, ctx, ws, "schedule/logs/response", "")
		if runs, _ := logsResp["runs"].([]any); len(runs) == 1 {
			if run, _ := runs[0].(map[string]any); run["status"] != "running" {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	runsList, _ := logsResp["runs"].([]any)
	if len(runsList) != 1 {
		t.Fatalf("expected 1 schedule run log, got %+v", logsResp)
	}
	if run, _ := runsList[0].(map[string]any); run["status"] == "running" {
		t.Fatalf("the scheduled run never finished: %+v", run)
	}

	// 6. Parity RPCs: project.add, directory_suggestions, file.upload, skills, pairing offer
	addPrjReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":      "project.add.request",
			"requestId": "req_prj_add",
			"cwd":       workDir,
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, addPrjReq)
	addPrjResp := readUntilSessionType(t, ctx, ws, "project.add.response", "")
	if addPrjResp["project"] == nil {
		t.Fatalf("expected project descriptor in project.add.response: %+v", addPrjResp)
	}

	upReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":       "file.upload.request",
			"requestId":  "req_up_1",
			"fileName":   "note.txt",
			"mimeType":   "text/plain",
			"size":       len("uploaded"),
			"modifiedAt": "2026-01-01T00:00:00Z",
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, upReq)

	// The bytes travel as binary frames, not as a JSON data field.
	beginFrame, err := terminal.EncodeFileBegin("req_up_1", terminal.FileBeginMetadata{
		Mime: "text/plain", Size: int64(len("uploaded")), Encoding: "binary",
		ModifiedAt: "2026-01-01T00:00:00Z", FileName: "note.txt",
	})
	if err != nil {
		t.Fatalf("encode begin: %v", err)
	}
	_ = ws.Write(ctx, websocket.MessageBinary, beginFrame)
	chunkFrame, err := terminal.EncodeFileChunk("req_up_1", []byte("uploaded"))
	if err != nil {
		t.Fatalf("encode chunk: %v", err)
	}
	_ = ws.Write(ctx, websocket.MessageBinary, chunkFrame)
	endFrame, err := terminal.EncodeFileEnd("req_up_1")
	if err != nil {
		t.Fatalf("encode end: %v", err)
	}
	_ = ws.Write(ctx, websocket.MessageBinary, endFrame)

	upResp := readUntilSessionType(t, ctx, ws, "file.upload.response", "")
	if upResp["file"] == nil {
		t.Fatalf("expected uploaded file in file.upload.response: %+v", upResp)
	}

	pairReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":      "daemon.get_pairing_offer.request",
			"requestId": "req_pair_1",
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, pairReq)
	pairResp := readUntilSessionType(t, ctx, ws, "daemon.get_pairing_offer.response", "")
	// A pairing offer only makes sense through a relay: without one the daemon reports
	// relayEnabled=false and no URL, rather than handing out a link that cannot connect.
	if enabled, _ := pairResp["relayEnabled"].(bool); enabled {
		t.Fatalf("relay is not configured in this harness, expected relayEnabled=false: %+v", pairResp)
	}
	if pairURL, _ := pairResp["url"].(string); pairURL != "" {
		t.Fatalf("expected no offer URL without a relay: %+v", pairResp)
	}

	// 7. File download token -> HTTP /api/files/download
	dlReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":      "file_download_token_request",
			"requestId": "req_dl_1",
			"cwd":       workDir,
			"path":      "hello.go",
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, dlReq)
	dlResp := readUntilSessionType(t, ctx, ws, "file_download_token_response", "")
	dlTok, _ := dlResp["token"].(string)
	if !strings.HasPrefix(dlTok, "dl_") {
		t.Fatalf("expected dl_ token, got %+v", dlResp)
	}
	httpResp, err := http.Get(ts.URL + "/api/files/download?token=" + dlTok)
	if err != nil {
		t.Fatal(err)
	}
	dlBody, _ := io.ReadAll(httpResp.Body)
	_ = httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK || string(dlBody) != "package main\n" {
		t.Fatalf("unexpected download response (%d): %q", httpResp.StatusCode, string(dlBody))
	}

	// 8. Workspace label persistence. The workspace has to exist: an assignment to an unknown one is
	// refused (workspace_not_found), as in Node. Use a dedicated directory rather than workDir because
	// step 5's scheduled run may have already created an active workspace on workDir.
	labelDir := filepath.Join(tmp, "label-repo")
	if err := os.MkdirAll(labelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_, labelledWorkspace, err := srv.store.CreateWorkspaceForDirectory(labelDir, "")
	if err != nil {
		t.Fatal(err)
	}
	lblAssignReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":        "workspace.label.assignment.set.request",
			"requestId":   "req_lbl_1",
			"workspaceId": labelledWorkspace.WorkspaceID,
			"label":       map[string]any{"name": "core", "color": "green"},
			"assigned":    true,
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, lblAssignReq)
	_ = readUntilSessionType(t, ctx, ws, "workspace.label.assignment.set.response", "")

	lblListReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":      "workspace.label.list.request",
			"requestId": "req_lbl_list",
			"subscribe": map[string]any{"subscriptionId": "sub_1"},
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, lblListReq)
	lblListResp := readUntilSessionType(t, ctx, ws, "workspace.label.list.response", "")
	lbls, _ := lblListResp["labels"].([]any)
	if len(lbls) != 1 {
		t.Fatalf("expected 1 persisted label, got %+v", lblListResp)
	}

	// 9. File subscription + live PollSubscriptionsOnce -> fs.file.update
	fSubReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":           "fs.file.subscribe.request",
			"requestId":      "req_fsub_1",
			"subscriptionId": "fsub_1",
			"cwd":            workDir,
			"path":           "hello.go",
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, fSubReq)
	_ = readUntilSessionType(t, ctx, ws, "fs.file.subscribe.response", "")

	if err := os.WriteFile(filepath.Join(workDir, "hello.go"), []byte("package main\n// updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv.PollSubscriptionsOnce(ctx)
	fUpd := readUntilSessionType(t, ctx, ws, "fs.file.update", "")
	if fUpd["subscriptionId"] != "fsub_1" {
		t.Fatalf("unexpected fs.file.update payload: %+v", fUpd)
	}

	// 10. Skills save_selection with targets (2026-10-19-x-ff-skill-install-targets parity)
	skReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":      "agent.skills.save_selection.request",
			"requestId": "req_sk_1",
			"selection": map[string]any{"mode": "all"},
			"targets":   []string{"agents"},
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, skReq)
	skResp := readUntilSessionType(t, ctx, ws, "agent.skills.save_selection.response", "")
	skTargetsObj, _ := skResp["targets"].(map[string]any)
	skSelected, _ := skTargetsObj["selected"].([]any)
	if len(skSelected) != 1 || skSelected[0] != "agents" {
		t.Fatalf("expected targets.selected=[agents] in skills save response: %+v", skResp)
	}
}
