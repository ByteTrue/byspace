package main_test

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"github.com/gorilla/websocket"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mcpRPC(t *testing.T, c *websocket.Conn, op string, r record) record {
	t.Helper()
	r["type"] = "mcp_server." + op + ".request"
	return rpc(t, c, r, "mcp_server."+op+".response")
}
func TestMCPListener(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	s := mcpRPC(t, c, "get_status", record{})["status"].(record)
	if s["enabled"] != false || len(s["mcpUrls"].([]any)) != 0 {
		t.Fatal(s)
	}
	s = mcpRPC(t, c, "configure", record{"enabled": true})["status"].(record)
	url := s["mcpUrls"].([]any)[0].(string)
	if !strings.HasPrefix(url, "http://127.0.0.1:") || strings.Contains(url, addr) {
		t.Fatal(s)
	}
	for path, status := range map[string]int{"/": 404, "/ws": 404, "/api/health": 404, "/_internal/mcp/agents": 404, "/mcp": 405} {
		r, e := http.Get(strings.TrimSuffix(url, "/mcp") + path)
		if e != nil {
			t.Fatal(e)
		}
		r.Body.Close()
		if r.StatusCode != status {
			t.Fatal(path, r.StatusCode)
		}
	}
	mcpRPC(t, c, "configure", record{"enabled": false})
	if r, e := http.Get(url); e == nil {
		r.Body.Close()
		t.Fatal("MCP still running")
	}
}
func mcpPost(t *testing.T, url, token string, status int, body string) record {
	t.Helper()
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != status {
		t.Fatalf("expected %d got %d", status, res.StatusCode)
	}
	var r record
	if status == 200 && json.NewDecoder(res.Body).Decode(&r) != nil {
		t.Fatal("invalid response")
	}
	return r
}

const mcpList = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

func TestMCPBearer(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	url := mcpRPC(t, c, "configure", record{"enabled": true})["status"].(record)["mcpUrls"].([]any)[0].(string)
	for _, permissions := range [][]string{{"full"}, {"access.manage"}, {}} {
		rpc(t, c, record{"type": "mcp_server.tokens.create.request", "permissions": permissions, "label": "Invalid"}, "rpc_error")
	}
	rpc(t, c, record{"type": "mcp_server.tokens.create.request", "permissions": []string{"daemon.read"}, "label": "Expired", "expiresAt": time.Now().Add(-time.Hour)}, "rpc_error")
	created := mcpRPC(t, c, "tokens.create", record{"label": "Test", "permissions": []string{"daemon.read"}})
	token := created["token"].(string)
	mcpPost(t, url, "", 401, mcpList)
	mcpPost(t, url, "invalid", 401, mcpList)
	listed := mcpPost(t, url, token, 200, mcpList)
	tools := listed["result"].(record)["tools"].([]any)
	found := false
	for _, v := range tools {
		switch v.(record)["name"] {
		case "list_profiles":
			found = true
		case "subscribe_agent", "browser_snapshot", "list_workspaces":
			t.Fatal("wrong scope")
		}
	}
	if !found {
		t.Fatal("missing profiles")
	}
	if mcpPost(t, url, token, 200, `{"jsonrpc":"2.0","id":"x","method":"tools/call","params":{"name":"list_profiles","arguments":{}}}`)["result"] == nil {
		t.Fatal("profiles failed")
	}
	for _, call := range []string{`"name":"list_profiles","arguments":{"serverId":"other"}`, `"name":"subscribe_agent","arguments":{}`} {
		if mcpPost(t, url, token, 200, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{`+call+`}}`)["error"] == nil {
			t.Fatal("accepted invalid tool call")
		}
	}
	f.ok("stop")
	addr = f.ok("start")["listen"].(string)
	c, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	url = mcpRPC(t, c, "get_status", record{})["status"].(record)["mcpUrls"].([]any)[0].(string)
	mcpPost(t, url, token, 200, mcpList)
	saved := mcpRPC(t, c, "access.list", record{})["credentials"].([]any)[0].(record)
	if saved["lastUsedAt"] == nil || saved["token"] != nil || saved["id"] != created["credential"].(record)["id"] {
		t.Fatal("access state")
	}
	mcpRPC(t, c, "credentials.revoke", record{"credentialId": saved["id"]})
	mcpPost(t, url, token, 401, mcpList)
}
func TestMCPModes(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	invite := rpc(t, c, record{"type": "access.invitation.create.request", "targetKind": "new_account", "targetLabel": "Teammate", "targetPermissions": []string{"daemon.read", "workspace.read"}}, "access.invitation.create.response")
	user, _ := invited(t, addr, invite["token"])
	for _, op := range []string{"configure", "access.list", "tokens.create", "get_status"} {
		if rpc(t, user, record{"type": "mcp_server." + op + ".request", "enabled": true}, "rpc_error")["code"] != "permission_denied" {
			t.Fatal(op)
		}
	}
	url := mcpRPC(t, c, "configure", record{"enabled": true, "auth": record{"defaultPermissions": []string{"daemon.read"}}})["status"].(record)["mcpUrls"].([]any)[0].(string)
	token := mcpRPC(t, c, "tokens.create", record{"label": "Test", "permissions": []string{"workspace.read"}})["token"].(string)
	mcpPost(t, url, "", 401, mcpList)
	if len(mcpPost(t, url, token, 200, mcpList)["result"].(record)["tools"].([]any)) != 0 {
		t.Fatal("scope escalation")
	}
	mcpRPC(t, c, "configure", record{"auth": record{"bearerTokens": false}})
	mcpPost(t, url, "", 200, mcpList)
	for key, val := range map[string]string{"Origin": "http://localhost", "Host": "untrusted.invalid"} {
		req, _ := http.NewRequest("POST", url, strings.NewReader(mcpList))
		req.Header.Set("Content-Type", "application/json")
		if key == "Host" {
			req.Host = val
		} else {
			req.Header.Set(key, val)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 403 {
			t.Fatal(key, r.StatusCode)
		}
	}
	mcpRPC(t, c, "configure", record{"auth": record{"oauth": true}})
	mcpPost(t, url, "", 401, mcpList)
	mcpPost(t, url, token, 401, mcpList)
	f.ok("daemon", "config", "set", "daemon.mcpServer.auth.bearerTokens", "true")
	f.ok("daemon", "reload")
	mcpPost(t, url, token, 200, mcpList)
}
func TestMCPOAuth(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	endpoint := mcpRPC(t, c, "configure", record{"enabled": true, "auth": record{"oauth": true, "bearerTokens": false}})["status"].(record)["mcpUrls"].([]any)[0].(string)
	origin := strings.TrimSuffix(endpoint, "/mcp")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request := func(method, path, body string, status int) (record, *url.URL) {
		t.Helper()
		req, _ := http.NewRequest(method, origin+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if path == "/oauth/register" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, e := client.Do(req)
		if e != nil {
			t.Fatal("OAuth request failed")
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("expected %d, got %d", status, res.StatusCode)
		}
		var data record
		json.NewDecoder(res.Body).Decode(&data)
		loc, _ := res.Location()
		return data, loc
	}
	meta, _ := request("GET", "/.well-known/oauth-protected-resource/mcp", "", 200)
	if meta["resource"] != endpoint {
		t.Fatal("wrong resource")
	}
	app, _ := request("POST", "/oauth/register", `{"client_name":"Fixture","redirect_uris":["http://127.0.0.1:32222/return"]}`, 201)
	verifier := strings.Repeat("x", 48)
	sum := sha256.Sum256([]byte(verifier))
	query := url.Values{"client_id": {app["client_id"].(string)}, "redirect_uri": {"http://127.0.0.1:32222/return"}, "resource": {endpoint}, "response_type": {"code"}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "state": {"test"}}
	for _, decision := range []string{"deny", "cancel", "approve", "code", "disable"} {
		_, waiting := request("GET", "/oauth/authorize?"+query.Encode(), "", 302)
		pending := mcpRPC(t, c, "access.list", record{})["approvals"].([]any)
		if len(pending) != 1 {
			t.Fatal("pending approval missing")
		}
		id := pending[0].(record)["id"]
		if decision == "disable" {
			mcpRPC(t, c, "configure", record{"auth": record{"oauth": false}})
			mcpRPC(t, c, "configure", record{"auth": record{"oauth": true}})
			request("GET", waiting.Path, "", 410)
			continue
		}
		method, body := "GET", ""
		switch decision {
		case "cancel":
			method, body = "POST", "cancel=1"
		case "code":
			code := mcpRPC(t, c, "approval_codes.create", record{"permissions": []string{"daemon.read"}})["code"].(string)
			method, body = "POST", "code="+code
		default:
			mcpRPC(t, c, "approvals.decide", record{"approvalId": id, "decision": decision, "permissions": []string{"daemon.read"}})
		}
		_, redirect := request(method, waiting.Path, body, 302)
		q := redirect.Query()
		if q.Get("state") != "test" {
			t.Fatal("state missing")
		}
		if decision == "deny" || decision == "cancel" {
			if q.Get("error") != "access_denied" {
				t.Fatal("wrong denial")
			}
			continue
		}
		form := url.Values{"client_id": query["client_id"], "redirect_uri": query["redirect_uri"], "code": {q.Get("code")}, "code_verifier": {verifier}, "grant_type": {"authorization_code"}}
		resp, _ := request("POST", "/oauth/token", form.Encode(), 200)
		request("POST", "/oauth/token", form.Encode(), 400)
		token := resp["access_token"].(string)
		mcpPost(t, endpoint, token, 200, mcpList)
		cred := mcpRPC(t, c, "access.list", record{})["credentials"].([]any)[0].(record)
		if cred["authKind"] != "oauth" || cred["label"] != "Fixture" {
			t.Fatal("wrong OAuth client")
		}
		mcpRPC(t, c, "credentials.revoke", record{"credentialId": cred["id"]})
		mcpPost(t, endpoint, token, 401, mcpList)
	}
}

// A restored home may contain damaged records. Only use an offline disposable
// fixture, then verify the result through the owner and MCP client interfaces.
func TestMCPRestoredHome(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	mcpRPC(t, c, "configure", record{"enabled": true, "auth": record{"oauth": true}})
	issued := mcpRPC(t, c, "tokens.create", record{"label": "Damaged", "permissions": []string{"workspace.read"}})
	f.ok("stop")
	db, err := sql.Open("sqlite3", filepath.Join(f.home, "byspace.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE mcp_grants SET metadata=replace(metadata,'workspace.read','daemon.read');UPDATE mcp_signing SET secret=x'00'`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	addr = f.ok("start")["listen"].(string)
	c, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	if mcpRPC(t, c, "get_status", record{})["status"].(record)["enabled"] != false {
		t.Fatal("damaged OAuth still running")
	}
	rpc(t, c, record{"type": "mcp_server.configure.request", "enabled": true}, "rpc_error")
	endpoint := mcpRPC(t, c, "configure", record{"enabled": true, "auth": record{"oauth": false}})["status"].(record)["mcpUrls"].([]any)[0].(string)
	mcpPost(t, endpoint, issued["token"].(string), 401, mcpList)
	if len(mcpRPC(t, c, "access.list", record{})["credentials"].([]any)) != 0 {
		t.Fatal("damaged grants shown as valid")
	}
}
func TestMCPExplicitWorkspace(t *testing.T) {
	f, addr := codexFixture(t)
	c, info := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	create := func(key string) record {
		return rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "idempotencyKey": key, "agent": record{"config": record{"provider": "codex", "cwd": ""}, "initialPrompt": "test", "clientMessageId": "draft:" + key}}, "workspace.create.response")["agent"].(record)
	}
	first, second := create("first"), create("second")
	wid := first["workspaceId"].(string)
	set := func(ids ...string) {
		b, _ := json.Marshal(append([]string{}, ids...))
		f.ok("daemon", "config", "set", "daemon.mcpServer.workspaceIds", string(b))
		f.ok("daemon", "reload")
	}
	set(wid)
	endpoint := mcpRPC(t, c, "configure", record{"enabled": true})["status"].(record)["mcpUrls"].([]any)[0].(string)
	token := mcpRPC(t, c, "tokens.create", record{"label": "Read one workspace", "permissions": []string{"daemon.read", "workspace.read"}})["token"].(string)
	call := func(name string, args record) record {
		t.Helper()
		b, _ := json.Marshal(record{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": record{"name": name, "arguments": args}})
		r := mcpPost(t, endpoint, token, 200, string(b))
		if r["error"] != nil {
			return nil
		}
		return r["result"].(record)["structuredContent"].(record)
	}
	if hosts := call("list_hosts", record{}); hosts == nil || hosts["self"].(record)["serverId"] != info["serverId"] || len(hosts["hosts"].([]any)) != 0 {
		t.Fatal("unexpected host directory")
	}
	for _, tool := range []string{"list_providers", "list_models", "inspect_provider"} {
		args := record{}
		if tool != "list_providers" {
			args["provider"] = "codex"
		}
		if call(tool, args) == nil {
			t.Fatal(tool)
		}
	}
	set(wid, second["workspaceId"].(string))
	list := call("list_workspaces", record{})["workspaces"].([]any)
	if len(list) != 1 || list[0].(record)["workspaceId"] != wid {
		t.Fatal("scope grew")
	}
	if call("inspect_workspace", record{"workspaceId": second["workspaceId"]}) != nil || call("get_agent_status", record{"agentId": second["id"]}) != nil {
		t.Fatal("other workspace accessible")
	}
	if call("inspect_workspace", record{"workspaceId": wid}) == nil || call("list_workspace_scripts", record{"workspaceId": wid}) == nil {
		t.Fatal("workspace metadata unavailable")
	}
	if len(call("list_agents", record{"workspaceId": wid})["agents"].([]any)) != 1 {
		t.Fatal("agent directory")
	}
	status := call("get_agent_status", record{"agentId": first["id"]})
	if status["status"] != "error" || status["snapshot"].(record)["cwd"] != nil || status["snapshot"].(record)["lastError"] != nil {
		t.Fatal("wrong agent summary")
	}
	set()
	if call("get_agent_status", record{"agentId": first["id"]}) != nil {
		t.Fatal("revoked target")
	}
}
func TestMCPErrors(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	for _, tc := range []struct {
		op       string
		expected string
		request  record
	}{
		{"approval_codes.create", "unavailable", record{"permissions": []string{"daemon.read"}}},
		{"tokens.create", "invalid_config", record{"label": "invalid\x00name", "permissions": []string{"daemon.read"}}},
		{"configure", "invalid_config", record{"enabled": true, "publicUrl": "https://example.invalid"}},
		{"configure", "invalid_config", record{"enabled": true, "tunnelProviderId": "cloudflare"}},
		{"configure", "invalid_config", record{"enabled": true, "workspaceIds": []string{}}},
	} {
		tc.request["type"] = "mcp_server." + tc.op + ".request"
		if r := rpc(t, c, tc.request, "rpc_error"); r["code"] != tc.expected {
			t.Fatal(tc.op, r["code"])
		}
	}
	if mcpRPC(t, c, "get_status", record{})["status"].(record)["enabled"] != false {
		t.Fatal("partial configuration")
	}
}
