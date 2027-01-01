package daemon

import (
	"encoding/json"
	"io"
	"maps"
	"mime"
	"net/http"
	"slices"
)

func mcpJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func (a *access) handleMCP(srv *http.Server, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 65536))
	if err != nil {
		w.WriteHeader(413)
		return
	}
	a.mu.Lock()
	if a.mcp.server != srv || "http://"+r.Host != a.mcp.origin || r.Context().Err() != nil {
		a.mu.Unlock()
		w.WriteHeader(403)
		return
	}
	if len(r.Header.Values("Origin")) > 0 && (r.URL.Path == "/mcp" || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != a.mcp.origin) {
		a.mu.Unlock()
		w.WriteHeader(403)
		return
	}
	if r.URL.Path != "/mcp" {
		defer a.mu.Unlock()
		a.serveOAuth(w, r, raw)
		return
	}
	if r.Method != "POST" {
		a.mu.Unlock()
		w.WriteHeader(405)
		return
	}
	scope, ok := a.mcpAuthorize(r)
	if !ok {
		challenge := "Bearer"
		if a.mcp.oauth.key != nil {
			challenge += ` resource_metadata="` + a.mcp.origin + `/.well-known/oauth-protected-resource/mcp"`
		}
		w.Header().Set("WWW-Authenticate", challenge)
		a.mu.Unlock()
		mcpJSON(w, 401, result{"error": "invalid_token"})
		return
	}
	if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
		a.mu.Unlock()
		w.WriteHeader(415)
		return
	}
	reply := a.mcpCall(raw, scope)
	a.mu.Unlock()
	if reply == nil {
		w.WriteHeader(202)
		return
	}
	mcpJSON(w, 200, reply)
}
func (a *access) mcpCall(raw []byte, scope mcpGrant) result {
	var req struct {
		JSONRPC, Method string
		ID              json.RawMessage
		Params          result
	}
	err := json.Unmarshal(raw, &req)
	reply := result{"jsonrpc": "2.0", "id": req.ID}
	fail := func(code int, msg string) result { reply["error"] = result{"code": code, "message": msg}; return reply }
	if !json.Valid(raw) {
		return fail(-32700, "Parse error")
	}
	if err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		return fail(-32600, "Invalid Request")
	}
	if req.ID == nil {
		return nil
	}
	catalog := scope.externalTools()
	switch req.Method {
	case "initialize":
		version := str(req.Params["protocolVersion"])
		switch version {
		case "2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05":
		default:
			version = "2025-11-25"
		}
		reply["result"] = result{"protocolVersion": version, "capabilities": result{"tools": result{}}, "serverInfo": result{"name": "byspace", "version": "1.0.0"}}
	case "ping":
		reply["result"] = result{}
	case "tools/list":
		tools := []result{}
		for _, name := range slices.Sorted(maps.Keys(catalog)) {
			t := catalog[name]
			tools = append(tools, result{"name": name, "description": t.description, "inputSchema": t.schema(name)})
		}
		reply["result"] = result{"tools": tools}
	case "tools/call":
		name := str(req.Params["name"])
		tool, available := catalog[name]
		if !available {
			return fail(-32602, "Tool unavailable")
		}
		args := result{}
		if v, ok := req.Params["arguments"]; ok {
			args = object(v)
		}
		if !tool.valid(name, args) {
			return fail(-32602, "Invalid arguments")
		}
		data := a.externalRead(scope, name, args)
		if data == nil {
			return fail(-32602, "Target unavailable")
		}
		b, _ := json.Marshal(data)
		reply["result"] = result{"content": []result{{"type": "text", "text": string(b)}}, "structuredContent": data}
	default:
		return fail(-32601, "Method not found")
	}
	return reply
}
