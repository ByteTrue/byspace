package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/bcrypt"

	"github.com/ByteTrue/byspace/internal/store"
)

func passwordIntPtr(v int) *int { return &v }

func fastDaemonPasswordHash(password string) (string, error) {
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	return string(hashed), err
}

func newFastPasswordStore(options daemonPasswordStoreOptions) *daemonPasswordStore {
	if options.hashPassword == nil {
		options.hashPassword = fastDaemonPasswordHash
	}
	return newDaemonPasswordStore(options)
}

func TestPasswordAttemptLimiterBoundsConcurrencyAndFailsFast(t *testing.T) {
	limiter := newPasswordAttemptLimiter(passwordLimiterOptions{
		maxConcurrent: passwordIntPtr(2),
		maxQueued:     passwordIntPtr(16),
		sleep:         func(int64) {},
	})
	const total = 20
	gates := make(chan chan struct{}, total)
	results := make(chan passwordVerifyResult, total)
	var active int32
	var maxActive int32
	for i := 0; i < total; i++ {
		go func() {
			result := limiter.Run(func() bool {
				current := atomic.AddInt32(&active, 1)
				for {
					observed := atomic.LoadInt32(&maxActive)
					if current <= observed || atomic.CompareAndSwapInt32(&maxActive, observed, current) {
						break
					}
				}
				gate := make(chan struct{})
				gates <- gate
				<-gate
				atomic.AddInt32(&active, -1)
				return true
			})
			results <- result
		}()
	}

	throttled := 0
	deadline := time.After(3 * time.Second)
	for throttled < 2 {
		select {
		case result := <-results:
			if result.Throttled {
				throttled++
			} else {
				t.Fatalf("unexpected non-throttled result before gates released: %+v", result)
			}
		case <-deadline:
			t.Fatalf("expected 2 throttled attempts, got %d", throttled)
		}
	}

	succeeded := 0
	for succeeded < total-2 {
		select {
		case gate := <-gates:
			close(gate)
			select {
			case result := <-results:
				if !result.OK || result.Throttled {
					t.Fatalf("released attempt = %+v, want ok", result)
				}
				succeeded++
			case <-time.After(3 * time.Second):
				t.Fatal("released attempt never returned")
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("expected more gated attempts, got %d", succeeded)
		}
	}
	if got := atomic.LoadInt32(&maxActive); got != 2 {
		t.Fatalf("max active attempts = %d, want 2", got)
	}
}

func TestPasswordAttemptLimiterBackoffAndReset(t *testing.T) {
	current := int64(10_000)
	var delays []int64
	limiter := newPasswordAttemptLimiter(passwordLimiterOptions{
		now:   func() int64 { return current },
		sleep: func(ms int64) { delays = append(delays, ms); current += ms },
	})
	for i := 0; i < 4; i++ {
		if result := limiter.Run(func() bool { return false }); result.Throttled || result.OK {
			t.Fatalf("failure %d = %+v", i+1, result)
		}
	}
	if len(delays) != 0 {
		t.Fatalf("first four failures waited: %v", delays)
	}
	for i := 0; i < 6; i++ {
		limiter.Run(func() bool { return false })
	}
	want := []int64{500, 1000, 2000, 4000, 5000, 5000}
	if len(delays) != len(want) {
		t.Fatalf("delays = %v, want %v", delays, want)
	}
	for i := range want {
		if delays[i] != want[i] {
			t.Fatalf("delays = %v, want %v", delays, want)
		}
	}

	// A valid password resets the failure streak after clearing the pending backoff.
	if result := limiter.Run(func() bool { return true }); !result.OK || result.Throttled {
		t.Fatalf("valid attempt = %+v", result)
	}
	delays = nil
	for i := 0; i < 4; i++ {
		limiter.Run(func() bool { return false })
	}
	if len(delays) != 0 {
		t.Fatalf("post-reset failures waited: %v", delays)
	}

	// Failures older than the reset window no longer schedule a backoff.
	for i := 0; i < 5; i++ {
		limiter.Run(func() bool { return false })
	}
	delays = nil
	current += 60_000
	limiter.Run(func() bool { return false })
	if len(delays) != 0 {
		t.Fatalf("failure after reset window waited: %v", delays)
	}
}

func TestDaemonPasswordStoreLifecycle(t *testing.T) {
	var persisted []string
	passwordStore := newFastPasswordStore(daemonPasswordStoreOptions{
		persistHash: func(hash string) error {
			persisted = append(persisted, hash)
			return nil
		},
	})
	if status := passwordStore.getStatus(); status.Configured || status.ManagedByEnv {
		t.Fatalf("initial status = %+v", status)
	}
	first := "first-password"
	result, err := passwordStore.setPassword(setDaemonPasswordInput{Password: &first})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || !result.PasswordConfigured || result.PreviousConfigured {
		t.Fatalf("set result = %+v", result)
	}
	if len(persisted) != 1 || persisted[0] == "" {
		t.Fatalf("persisted = %v", persisted)
	}
	if verify := passwordStore.verify("first-password"); !verify.OK || verify.Throttled {
		t.Fatalf("verify correct = %+v", verify)
	}
	if verify := passwordStore.verify("wrong-password"); verify.OK || verify.Throttled {
		t.Fatalf("verify wrong = %+v", verify)
	}

	second := "second-password"
	result, err = passwordStore.setPassword(setDaemonPasswordInput{
		Password:          &second,
		CurrentPassword:   "first-password",
		IsLocalCredential: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || !result.PasswordConfigured || !result.PreviousConfigured {
		t.Fatalf("change result = %+v", result)
	}
	if verify := passwordStore.verify("first-password"); verify.OK {
		t.Fatal("old password still verifies after change")
	}

	result, err = passwordStore.setPassword(setDaemonPasswordInput{
		Password:          nil,
		CurrentPassword:   "second-password",
		IsLocalCredential: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || result.PasswordConfigured || !result.PreviousConfigured {
		t.Fatalf("remove result = %+v", result)
	}
	if len(persisted) != 3 || persisted[2] != "" {
		t.Fatalf("persisted clear = %v", persisted)
	}
	if status := passwordStore.getStatus(); status.Configured {
		t.Fatalf("status after removal = %+v", status)
	}
}

func TestDaemonPasswordStoreValidationAndErrors(t *testing.T) {
	passwordStore := newFastPasswordStore(daemonPasswordStoreOptions{})
	cases := []struct {
		name     string
		password string
		wantCode string
	}{
		{"empty", "", daemonPasswordErrInvalidPassword},
		{"blank spaces", "        ", daemonPasswordErrInvalidPassword},
		{"short password", "short", daemonPasswordErrInvalidPassword},
		{"73 ascii bytes", strings.Repeat("a", 73), daemonPasswordErrInvalidPassword},
		{"19 emoji bytes 76", strings.Repeat("🔐", 19), daemonPasswordErrInvalidPassword},
	}
	for _, tc := range cases {
		value := tc.password
		_, err := passwordStore.setPassword(setDaemonPasswordInput{Password: &value})
		passwordErr, ok := err.(*daemonPasswordError)
		if !ok || passwordErr.Code() != tc.wantCode {
			t.Fatalf("%s: err = %v, want %s", tc.name, err, tc.wantCode)
		}
	}
	exact := strings.Repeat("a", 72)
	if _, err := passwordStore.setPassword(setDaemonPasswordInput{Password: &exact}); err != nil {
		t.Fatalf("72-byte password rejected: %v", err)
	}

	// Missing and wrong current passwords are distinct errors on remote sessions.
	next := "next-password-123"
	_, err := passwordStore.setPassword(setDaemonPasswordInput{Password: &next})
	if passwordErr, ok := err.(*daemonPasswordError); !ok || passwordErr.Code() != daemonPasswordErrCurrentPasswordNeeded {
		t.Fatalf("missing current password err = %v", err)
	}
	_, err = passwordStore.setPassword(setDaemonPasswordInput{Password: &next, CurrentPassword: "wrong"})
	if passwordErr, ok := err.(*daemonPasswordError); !ok || passwordErr.Code() != daemonPasswordErrIncorrectPassword {
		t.Fatalf("wrong current password err = %v", err)
	}
	// Local credential recovery needs no current password.
	if _, err := passwordStore.setPassword(setDaemonPasswordInput{
		Password:          &next,
		IsLocalCredential: true,
	}); err != nil {
		t.Fatalf("local recovery failed: %v", err)
	}

	envStore := newFastPasswordStore(daemonPasswordStoreOptions{
		initialHash:  "$2a$12$env",
		managedByEnv: true,
	})
	if _, err := envStore.setPassword(setDaemonPasswordInput{Password: &next, IsLocalCredential: true}); err == nil {
		t.Fatal("env-managed password accepted a mutation")
	} else if passwordErr, ok := err.(*daemonPasswordError); !ok || passwordErr.Code() != daemonPasswordErrManagedByEnv {
		t.Fatalf("env-managed err = %v", err)
	}
}

func TestInitialDaemonPasswordEnforcesEnvironmentPolicy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   string
		wantErr string
	}{
		{name: "short", value: "short", wantErr: "at least 8 characters"},
		{name: "whitespace only", value: "        ", wantErr: "whitespace"},
		{name: "more than 72 bytes", value: strings.Repeat("a", 73), wantErr: "72 bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BYSPACE_PASSWORD", tc.value)
			_, _, err := initialDaemonPassword(store.New(t.TempDir()))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("initialDaemonPassword(%q) error = %v, want containing %q", tc.value, err, tc.wantErr)
			}
		})
	}
	t.Run("valid", func(t *testing.T) {
		t.Setenv("BYSPACE_PASSWORD", "  eight-chars  ")
		hash, managed, err := initialDaemonPassword(store.New(t.TempDir()))
		if err != nil || !managed || !VerifyDaemonPassword(hash, "eight-chars") {
			t.Fatalf("initialDaemonPassword(valid) = hash %q managed=%v err=%v", hash, managed, err)
		}
	})
	t.Run("invalid utf8", func(t *testing.T) {
		value := string([]byte{'a', 'b', 'c', 'd', 'e', 'f', 'g', 0xff})
		if passwordErr := validateDaemonPassword(value); passwordErr == nil || !strings.Contains(passwordErr.message, "valid UTF-8") {
			t.Fatalf("validateDaemonPassword(invalid utf8) = %v", passwordErr)
		}
	})
}

func TestDaemonPasswordStoreReloadAndStaleVerification(t *testing.T) {
	hashA, _ := fastDaemonPasswordHash("from-disk-a")
	hashB, _ := fastDaemonPasswordHash("from-disk-b")
	passwordStore := newFastPasswordStore(daemonPasswordStoreOptions{initialHash: hashA})

	// A reload that rotates while a comparison is in flight invalidates the old result.
	var wg sync.WaitGroup
	started := make(chan struct{})
	release := make(chan struct{})
	passwordStore.comparePassword = func(candidate, hash string) bool {
		if candidate == "from-disk-a" && hash == hashA {
			close(started)
			<-release
			return true
		}
		return store.VerifyDaemonPassword(hash, candidate)
	}
	var verifyResult passwordVerifyResult
	wg.Add(1)
	go func() {
		defer wg.Done()
		verifyResult = passwordStore.verify("from-disk-a")
	}()
	<-started
	reload := passwordStore.reloadFromPersisted(hashB)
	if !reload.Changed || !reload.Configured || !reload.PreviousConfigured {
		t.Fatalf("reload result = %+v", reload)
	}
	close(release)
	wg.Wait()
	if verifyResult.OK {
		t.Fatal("verification that started before rotation admitted the old password")
	}

	noop := passwordStore.reloadFromPersisted(hashB)
	if noop.Changed {
		t.Fatalf("identical reload changed: %+v", noop)
	}
	managed := newFastPasswordStore(daemonPasswordStoreOptions{initialHash: hashA, managedByEnv: true})
	if got := managed.reloadFromPersisted(hashB); got.Changed || !got.Configured {
		t.Fatalf("env-managed reload = %+v", got)
	}
}

func waitForWebSocketClose(ctx context.Context, ws *websocket.Conn) (int, error) {
	for {
		_, _, err := ws.Read(ctx)
		if err != nil {
			return int(websocket.CloseStatus(err)), err
		}
	}
}

func TestDaemonPasswordRPCLifecycleAndEviction(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	owner := newOwnerTestServer(t, srv)

	dial := func(clientID, clientType string, auth map[string]any) (*websocket.Conn, map[string]any) {
		t.Helper()
		ws, _, err := websocket.Dial(ctx, wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ws.CloseNow() })
		hello := map[string]any{
			"type": "hello", "clientId": clientID, "clientType": clientType,
			"protocolVersion": 1, "appVersion": "0.37.1",
		}
		if auth != nil {
			hello["auth"] = auth
		}
		raw, _ := json.Marshal(hello)
		if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
			t.Fatal(err)
		}
		return ws, readUntilSessionType(t, ctx, ws, "status", "server_info")
	}

	localWS, localInfo := owner.dialAndReadHello(t, ctx, nil)
	if localInfo["passwordConfigured"] != false || localInfo["localCredentialAuth"] != true {
		t.Fatalf("initial server_info = %+v", localInfo)
	}
	features, _ := localInfo["features"].(map[string]any)
	if features["connectedClients"] != true || features["daemonPasswordManagement"] != true {
		t.Fatalf("features = %+v", features)
	}
	localReader := startSessionFrameReader(t, localWS)
	localReader.setLatestServerInfo(localInfo)

	remoteB, remoteInfo := dial("remote-b", "browser", nil)
	if remoteInfo["localCredentialAuth"] != false {
		t.Fatalf("remote localCredentialAuth = %+v", remoteInfo)
	}
	remoteClose := make(chan error, 1)
	go func() {
		_, err := waitForWebSocketClose(ctx, remoteB)
		remoteClose <- err
	}()

	requestPassword := func(ws *websocket.Conn, requestID string, password any, current string) map[string]any {
		t.Helper()
		message := map[string]any{
			"type": "daemon.auth.password.set.request", "requestId": requestID, "password": password,
		}
		if current != "" {
			message["currentPassword"] = current
		}
		sendSessionFrame(t, ctx, ws, message)
		if ws == localWS {
			return localReader.waitRequest(t, ctx, requestID)
		}
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var envelope struct {
				Type    string `json:"type"`
				Message struct {
					Type    string         `json:"type"`
					Payload map[string]any `json:"payload"`
				} `json:"message"`
			}
			if json.Unmarshal(data, &envelope) != nil || envelope.Type != "session" {
				continue
			}
			if envelope.Message.Type == "status" && envelope.Message.Payload["status"] == "server_info" {
				continue
			}
			if envelope.Message.Type == "rpc_error" && envelope.Message.Payload["requestId"] == requestID {
				return envelope.Message.Payload
			}
			if envelope.Message.Type == "daemon.auth.password.set.response" && envelope.Message.Payload["requestId"] == requestID {
				return envelope.Message.Payload
			}
		}
	}

	first := "first-password-123"
	setResp := requestPassword(localWS, "set_1", first, "")
	if setResp["passwordConfigured"] != true || setResp["disconnectedSessionCount"] != float64(1) {
		t.Fatalf("set response = %+v", setResp)
	}
	select {
	case err := <-remoteClose:
		if code := int(websocket.CloseStatus(err)); code != 4401 {
			t.Fatalf("evicted remote close = %d (err=%v), want 4401", code, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("remote session was not evicted")
	}
	// The local session stays connected and receives updated server_info.
	deadline := time.Now().Add(3 * time.Second)
	for {
		latest := localReader.latestServerInfo()
		if latest != nil && latest["passwordConfigured"] == true {
			break
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	latestInfo := localReader.latestServerInfo()
	if latestInfo == nil || latestInfo["passwordConfigured"] != true || latestInfo["passwordManagedByEnv"] != false {
		t.Fatalf("updated server_info = %+v", latestInfo)
	}
	if got := srv.Store().DaemonPasswordHash(); got == "" {
		t.Fatal("password hash was not persisted")
	}

	// HTTP enforcement and status fields change immediately, without a restart.
	unauth := httptest.NewRecorder()
	srv.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/status = %d, want 401", unauth.Code)
	}
	authReq := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	authReq.Header.Set("Authorization", "Bearer "+first)
	authRec := httptest.NewRecorder()
	srv.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("authenticated /api/status = %d, want 200", authRec.Code)
	}
	var statusBody map[string]any
	_ = json.Unmarshal(authRec.Body.Bytes(), &statusBody)
	if statusBody["passwordConfigured"] != true || statusBody["passwordManagedByEnv"] != false {
		t.Fatalf("/api/status = %+v", statusBody)
	}

	// A password-authenticated remote client must prove the current password to change it.
	remoteCaller, callerInfo := dial("remote-caller", "browser", map[string]any{"kind": "password", "password": first})
	if callerInfo["localCredentialAuth"] != false || callerInfo["passwordConfigured"] != true {
		t.Fatalf("caller server_info = %+v", callerInfo)
	}
	missing := requestPassword(remoteCaller, "change_missing", "second-password-123", "")
	if missing["code"] != daemonPasswordErrCurrentPasswordNeeded {
		t.Fatalf("missing current password = %+v", missing)
	}
	wrong := requestPassword(remoteCaller, "change_wrong", "second-password-123", "not-the-password")
	if wrong["code"] != daemonPasswordErrIncorrectPassword {
		t.Fatalf("wrong current password = %+v", wrong)
	}

	// Another password session is evicted when the change succeeds; the caller and local survive.
	remoteC, _ := dial("remote-c", "mobile", map[string]any{"kind": "password", "password": first})
	remoteCClose := make(chan error, 1)
	go func() {
		_, err := waitForWebSocketClose(ctx, remoteC)
		remoteCClose <- err
	}()
	second := "second-password-123"
	changed := requestPassword(remoteCaller, "change_ok", second, first)
	if changed["passwordConfigured"] != true || changed["disconnectedSessionCount"] != float64(1) {
		t.Fatalf("change response = %+v", changed)
	}
	select {
	case err := <-remoteCClose:
		if code := int(websocket.CloseStatus(err)); code != 4401 {
			t.Fatalf("evicted second remote close = %d (err=%v), want 4401", code, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the other password session was not evicted")
	}

	// The local credential can recover without the current password and can clear the password.
	recovered := "recovered-password-123"
	recoverResp := requestPassword(localWS, "recover", recovered, "")
	if recoverResp["passwordConfigured"] != true || recoverResp["disconnectedSessionCount"] != float64(1) {
		t.Fatalf("local recovery = %+v", recoverResp)
	}
	removeResp := requestPassword(localWS, "remove", nil, "")
	if removeResp["passwordConfigured"] != false || removeResp["disconnectedSessionCount"] != float64(0) {
		t.Fatalf("remove response = %+v", removeResp)
	}
	if srv.Store().DaemonPasswordHash() != "" {
		t.Fatal("password was not cleared from disk")
	}
}

func TestDaemonPasswordEnvManagedAndOldConfigPatchIgnored(t *testing.T) {
	t.Setenv("BYSPACE_PASSWORD", "env-controlled-123")
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	owner := newOwnerTestServer(t, srv)
	ws, info := owner.dialAndReadHello(t, ctx, nil)
	if info["passwordConfigured"] != true || info["passwordManagedByEnv"] != true {
		t.Fatalf("env server_info = %+v", info)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "daemon.auth.password.set.request", "requestId": "env_set", "password": "new-password-123",
	})
	rpc := readUntilSessionType(t, ctx, ws, "rpc_error", "")
	if rpc["code"] != daemonPasswordErrManagedByEnv {
		t.Fatalf("env rpc error = %+v", rpc)
	}

	// The old config-patch password path is ignored; it cannot bypass RPC verification.
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "set_daemon_config_request", "requestId": "old_patch",
		"config": map[string]any{"auth": map[string]any{"password": nil}},
	})
	_ = readUntilSessionType(t, ctx, ws, "set_daemon_config_response", "")
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "daemon.auth.password.set.request", "requestId": "env_set_2", "password": "new-password-123",
	})
	rpc = readUntilSessionType(t, ctx, ws, "rpc_error", "")
	if rpc["code"] != daemonPasswordErrManagedByEnv {
		t.Fatalf("env rpc after patch = %+v", rpc)
	}
}

func TestDaemonPasswordReloadFromDiskEvictsRemoteSessions(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	owner := newOwnerTestServer(t, srv)

	dial := func(clientID string, auth map[string]any) *websocket.Conn {
		ws, _, err := websocket.Dial(ctx, wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ws.CloseNow() })
		hello := map[string]any{"type": "hello", "clientId": clientID, "clientType": "browser", "protocolVersion": 1}
		if auth != nil {
			hello["auth"] = auth
		}
		raw, _ := json.Marshal(hello)
		_ = ws.Write(ctx, websocket.MessageText, raw)
		readUntilSessionType(t, ctx, ws, "status", "server_info")
		return ws
	}
	localWS, _ := owner.dialAndReadHello(t, ctx, map[string]any{
		"type": "hello", "clientId": "local-reload", "clientType": "browser", "protocolVersion": 1,
	})
	remoteWS := dial("remote-reload", nil)
	remoteClose := make(chan error, 1)
	go func() {
		_, err := waitForWebSocketClose(ctx, remoteWS)
		remoteClose <- err
	}()

	hash, err := fastDaemonPasswordHash("disk-password-123")
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Store().SetDaemonPasswordHash(hash); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, ctx, localWS, map[string]any{
		"type": "daemon.config.reload.request", "requestId": "reload_pw",
	})
	var report map[string]any
	var reloadedInfo map[string]any
	for report == nil || reloadedInfo == nil {
		_, data, err := localWS.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var envelope struct {
			Type    string `json:"type"`
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if json.Unmarshal(data, &envelope) != nil || envelope.Type != "session" {
			continue
		}
		if envelope.Message.Type == "status" && envelope.Message.Payload["status"] == "server_info" {
			reloadedInfo = envelope.Message.Payload
		}
		if envelope.Message.Type == "daemon.config.reload.response" {
			report = envelope.Message.Payload
		}
	}
	applied, _ := report["appliedPaths"].([]any)
	found := false
	for _, path := range applied {
		if path == "daemon.auth.password" {
			found = true
		}
	}
	if !found {
		t.Fatalf("reload report = %+v, want daemon.auth.password in appliedPaths", report)
	}
	select {
	case err := <-remoteClose:
		if code := int(websocket.CloseStatus(err)); code != 4401 {
			t.Fatalf("remote close after reload = %d (err=%v), want 4401", code, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("remote session was not evicted after password reload")
	}
	if reloadedInfo == nil || reloadedInfo["passwordConfigured"] != true {
		t.Fatalf("server_info after reload = %+v", reloadedInfo)
	}
}

func TestDaemonPasswordThrottlesHTTPAndWebSocket(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	setDaemonPassword(t, srv, "correct-password")
	srv.passwords.limiter = newPasswordAttemptLimiter(passwordLimiterOptions{
		maxConcurrent: passwordIntPtr(1),
		maxQueued:     passwordIntPtr(0),
		sleep:         func(int64) {},
	})
	started := make(chan struct{})
	release := make(chan struct{})
	srv.passwords.comparePassword = func(candidate, hash string) bool {
		if candidate == "slow-wrong" {
			select {
			case <-started:
			default:
				close(started)
			}
			<-release
			return false
		}
		return store.VerifyDaemonPassword(hash, candidate)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	firstDone := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
		req.Header.Set("Authorization", "Bearer slow-wrong")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		firstDone <- rec.Code
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first verification never started")
	}

	secondReq := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	secondReq.Header.Set("Authorization", "Bearer another-wrong")
	secondRec := httptest.NewRecorder()
	srv.ServeHTTP(secondRec, secondReq)
	if secondRec.Code != http.StatusTooManyRequests {
		t.Fatalf("throttled HTTP status = %d, want 429", secondRec.Code)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	raw, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": "throttled-ws", "clientType": "browser", "protocolVersion": 1,
		"auth": map[string]any{"kind": "password", "password": "another-wrong"},
	})
	_ = ws.Write(ctx, websocket.MessageText, raw)
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != 1013 {
		t.Fatalf("throttled WS close = %v, want 1013", websocket.CloseStatus(err))
	}
	close(release)
	select {
	case code := <-firstDone:
		if code != http.StatusUnauthorized {
			t.Fatalf("first HTTP status = %d, want 401", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first HTTP request never finished")
	}
}

func TestConnectedClientsListObservationAndCurrentSession(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	owner := newOwnerTestServer(t, srv)

	dial := func(clientID, clientType string, auth map[string]any) *websocket.Conn {
		ws, _, err := websocket.Dial(ctx, wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ws.CloseNow() })
		hello := map[string]any{
			"type": "hello", "clientId": clientID, "clientType": clientType,
			"protocolVersion": 1, "appVersion": "0.37.1",
		}
		if auth != nil {
			hello["auth"] = auth
		}
		raw, _ := json.Marshal(hello)
		_ = ws.Write(ctx, websocket.MessageText, raw)
		readUntilSessionType(t, ctx, ws, "status", "server_info")
		return ws
	}
	ownerWS, _ := owner.dialAndReadHello(t, ctx, nil)

	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "daemon.clients.list.request", "requestId": "clients_1", "observe": true,
	})
	list := readUntilSessionType(t, ctx, ownerWS, "daemon.clients.list.response", "")
	if list["subscriptionId"] == nil || list["subscriptionId"] == "" {
		t.Fatalf("observe response missing subscriptionId: %+v", list)
	}
	sessions, _ := list["sessions"].([]any)
	if len(sessions) != 1 {
		t.Fatalf("initial sessions = %+v", list["sessions"])
	}
	firstSession := sessions[0].(map[string]any)
	if firstSession["isCurrentSession"] != true || firstSession["clientType"] != "cli" ||
		firstSession["authMethod"] != "local_credential" || firstSession["transport"] != "local_ipc" {
		t.Fatalf("initial session = %+v", firstSession)
	}

	remoteWS := dial("remote-phone", "mobile", nil)
	changed := readUntilSessionType(t, ctx, ownerWS, "daemon.clients.changed", "")
	changedSessions, _ := changed["sessions"].([]any)
	if len(changedSessions) != 2 {
		t.Fatalf("changed sessions = %+v", changed["sessions"])
	}
	var ownerEntry, phoneEntry map[string]any
	for _, raw := range changedSessions {
		entry := raw.(map[string]any)
		switch entry["clientType"] {
		case "cli":
			ownerEntry = entry
		case "mobile":
			phoneEntry = entry
		}
	}
	if ownerEntry == nil || ownerEntry["isCurrentSession"] != true {
		t.Fatalf("owner session = %+v", ownerEntry)
	}
	if phoneEntry == nil || phoneEntry["isCurrentSession"] != false || phoneEntry["authMethod"] != "unprotected" {
		t.Fatalf("phone session = %+v", phoneEntry)
	}

	sendSessionFrame(t, ctx, remoteWS, map[string]any{
		"type": "daemon.clients.list.request", "requestId": "clients_phone",
	})
	phoneList := readUntilSessionType(t, ctx, remoteWS, "daemon.clients.list.response", "")
	phoneSessions, _ := phoneList["sessions"].([]any)
	currentForPhone := 0
	for _, raw := range phoneSessions {
		entry := raw.(map[string]any)
		if entry["clientType"] == "mobile" && entry["isCurrentSession"] == true {
			currentForPhone++
		}
	}
	if currentForPhone != 1 {
		t.Fatalf("phone list current marking = %+v", phoneSessions)
	}

	_ = remoteWS.Close(websocket.StatusNormalClosure, "bye")
	afterClose := readUntilSessionType(t, ctx, ownerWS, "daemon.clients.changed", "")
	afterSessions, _ := afterClose["sessions"].([]any)
	if len(afterSessions) != 2 {
		t.Fatalf("sessions after disconnect = %+v", afterClose["sessions"])
	}
	retainedPhone := false
	for _, raw := range afterSessions {
		entry := raw.(map[string]any)
		if entry["clientType"] == "mobile" && entry["socketCount"] == float64(0) {
			retainedPhone = true
		}
	}
	if !retainedPhone {
		t.Fatalf("phone session not retained as reconnecting: %+v", afterClose["sessions"])
	}
}

type sessionFrameReader struct {
	frames chan map[string]any
	errs   chan error
	mu     sync.Mutex
	latest map[string]any
}

func (r *sessionFrameReader) setLatestServerInfo(payload map[string]any) {
	r.mu.Lock()
	r.latest = payload
	r.mu.Unlock()
}

func (r *sessionFrameReader) latestServerInfo() map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.latest
}

func startSessionFrameReader(t *testing.T, ws *websocket.Conn) *sessionFrameReader {
	t.Helper()
	reader := &sessionFrameReader{
		frames: make(chan map[string]any, 128),
		errs:   make(chan error, 1),
	}
	go func() {
		for {
			_, data, err := ws.Read(context.Background())
			if err != nil {
				reader.errs <- err
				return
			}
			var envelope struct {
				Type    string `json:"type"`
				Message struct {
					Type    string         `json:"type"`
					Payload map[string]any `json:"payload"`
				} `json:"message"`
			}
			if json.Unmarshal(data, &envelope) != nil || envelope.Type != "session" {
				continue
			}
			payload := envelope.Message.Payload
			if envelope.Message.Type == "status" && payload["status"] == "server_info" {
				reader.setLatestServerInfo(payload)
			}
			reader.frames <- map[string]any{"type": envelope.Message.Type, "payload": payload}
		}
	}()
	return reader
}

func (r *sessionFrameReader) waitRequest(t *testing.T, ctx context.Context, requestID string) map[string]any {
	t.Helper()
	for {
		select {
		case frame := <-r.frames:
			payload, _ := frame["payload"].(map[string]any)
			if payload["requestId"] != requestID {
				continue
			}
			switch frame["type"] {
			case "rpc_error", "daemon.auth.password.set.response":
				return payload
			}
		case err := <-r.errs:
			t.Fatalf("session reader ended: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestDaemonPasswordRPCRequiresPasswordFieldAndReportsThrottle(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	setDaemonPassword(t, srv, "existing-password-123")
	owner := newOwnerTestServer(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _ := owner.dialAndReadHello(t, ctx, nil)
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "daemon.auth.password.set.request", "requestId": "missing_key",
	})
	rejected := readUntilSessionType(t, ctx, ws, "rpc_error", "")
	if rejected["code"] != daemonPasswordErrInvalidPassword {
		t.Fatalf("missing password key = %+v", rejected)
	}
	if !VerifyDaemonPassword(srv.Store().DaemonPasswordHash(), "existing-password-123") {
		t.Fatal("a request without a password field cleared the stored password")
	}
}
