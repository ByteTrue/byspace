package daemon

import (
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/config"
)

// The daemon mutex serializes grants, listener replacement and tool calls.
// Never mount these routes on the daemon or accept forwarded addresses.
type mcpService struct {
	oauth    oauthState
	server   *http.Server
	origin   string
	settings result
}

func (m *mcpService) stop() {
	m.oauth = oauthState{}
	if m.server != nil {
		m.server.Close()
		m.server = nil
		m.origin = ""
	}
}
func (m *mcpService) status() result {
	urls := []string{}
	if m.server != nil {
		urls = append(urls, m.origin+"/mcp")
	}
	return result{"enabled": m.server != nil, "auth": m.settings["auth"], "mcpUrls": urls, "tunnel": nil, "publicUrl": nil}
}

var damagedSigningKey = errors.New("mcp_signing_key: Cannot read OAuth signing key")
var badMCP = errors.New("invalid_config: Invalid MCP settings or unsupported exposure")

func (a *access) loadMCP() error {
	if _, err := a.db.Exec(mcpSchema); err != nil {
		return err
	}
	v, ok := a.relay.live.Value("daemon.mcpServer")
	if !ok {
		v = result{}
	}
	err := a.configureMCP(object(v), nil)
	if err != nil {
		a.mcp.stop()
		if errors.Is(err, damagedSigningKey) {
			return nil
		}
	}
	return err
}

func (a *access) configureMCP(patch result, grantor *account) error {
	save := grantor != nil
	m := &a.mcp
	if patch == nil || patch["publicUrl"] != nil || patch["tunnelProviderId"] != nil {
		return badMCP
	}
	next := result{"enabled": false, "auth": result{"bearerTokens": true, "oauth": false, "defaultPermissions": []any{}}}
	if save {
		next = maps.Clone(m.settings)
	}
	if v, ok := patch["enabled"]; ok {
		if _, ok := v.(bool); !ok {
			return badMCP
		}
		next["enabled"] = v
	}
	if v, ok := patch["workspaceIds"]; ok {
		// This allowlist can only come from the local configuration, never a remote RPC.
		if save || array(v) == nil || len(array(v)) > 64 {
			return badMCP
		}
		seen := map[string]bool{}
		for _, x := range array(v) {
			id := str(x)
			if !validWorkspaceID.MatchString(id) || seen[id] {
				return badMCP
			}
			seen[id] = true
		}
		next["workspaceIds"] = v
	}
	auth := maps.Clone(object(next["auth"]))
	if raw, exists := patch["auth"]; exists {
		if object(raw) == nil {
			return badMCP
		}
		for k, v := range object(raw) {
			switch k {
			case "bearerTokens", "oauth":
				if _, ok := v.(bool); !ok {
					return badMCP
				}
			case "defaultPermissions":
				if array(v) == nil {
					return badMCP
				}
			default:
				return badMCP
			}
			auth[k] = v
		}
	}
	defaults := mcpDefaults(auth)
	if len(defaults) > 0 && !mcpScope(defaults) {
		return badMCP
	}
	if save && len(defaults) > 0 && !grantor.permits(defaults) {
		return denied
	}
	// Unauthenticated loopback is an explicit owner-only setting.
	if save && auth["bearerTokens"] == false && auth["oauth"] == false && grantor.ID != "owner" {
		return denied
	}
	next["auth"] = auth
	oauth := m.oauth
	if auth["oauth"] == true && next["enabled"] == true {
		key, err := a.oauthKey()
		if err != nil {
			if !save {
				m.settings = next
			}
			return err
		}
		if oauth.key == nil {
			oauth = oauthState{key: key, waiting: map[string]*oauthRequest{}, codes: map[string]*oauthRequest{}, tickets: map[string]oauthDecision{}}
		}
	} else {
		oauth = oauthState{}
	}
	var ln net.Listener
	var err error
	if next["enabled"] == true && m.server == nil {
		ln, err = net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return err
		}
	}
	if save {
		err = config.Edit(a.home, func(d config.Document) error { return d.Set("daemon.mcpServer", next, false) })
		if err != nil {
			if ln != nil {
				ln.Close()
			}
			return err
		}
		live := a.relay.live
		doc := maps.Clone(live.Current)
		if x := object(doc["daemon"]); x != nil {
			doc["daemon"] = maps.Clone(x)
		}
		doc.Set("daemon.mcpServer", next, false)
		live.Current = doc
	}
	cleared := m.oauth.key != nil && oauth.key == nil
	m.oauth = oauth
	m.settings = next
	if cleared {
		a.mcpNotify("mcp_server.access")
	}
	if next["enabled"] == false {
		m.stop()
	}
	if ln != nil {
		srv := &http.Server{ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
		m.origin = "http://" + ln.Addr().String()
		m.server = srv
		srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { a.handleMCP(srv, w, r) })
		go srv.Serve(ln)
	}
	a.mcpNotify("mcp_server.status")
	return nil
}

func (a *access) mcpNotify(topic string) {
	for p := range a.peers {
		for id, name := range p.subscriptions {
			if name != topic {
				continue
			}
			caller := a.caller(p)
			if topic == "mcp_server.access" {
				if caller.can("access.manage") {
					if out, err := a.mcpAccess(); err == nil {
						out["subscriptionId"] = id
						p.emit(topic+".changed", out)
					}
				}
				continue
			}
			if !caller.can("daemon.read") || !caller.can("tunnel.manage") {
				continue
			}
			p.emit(topic+".changed", result{"subscriptionId": id, "status": a.mcp.status()})
		}
	}
}
func (a *access) mcpFrame(p *peer, raw json.RawMessage) bool {
	var req struct {
		Type, RequestID string
		Observe         bool
	}
	if json.Unmarshal(raw, &req) != nil || !strings.HasPrefix(req.Type, "mcp_server.") {
		return false
	}
	caller := a.caller(p)
	var err error
	out := result{}
	switch req.Type {
	case "mcp_server.get_status.request":
		if !caller.can("daemon.read") || !caller.can("tunnel.manage") {
			err = denied
			break
		}
		out["status"] = a.mcp.status()
		if req.Observe {
			p.subscribe(out, "mcp_server.status")
		}
	case "mcp_server.configure.request":
		if !caller.can("access.manage") || !caller.can("tunnel.manage") {
			err = denied
			break
		}
		var patch result
		json.Unmarshal(raw, &patch)
		err = a.configureMCP(patch, &caller)
		out["status"] = a.mcp.status()
	default:
		out, err = a.mcpManage(p, caller, raw)
	}
	if err != nil {
		code, msg, ok := strings.Cut(err.Error(), ": ")
		if !ok || strings.ContainsAny(code, " /\\") {
			code, msg = "mcp_server_error", "MCP operation failed"
		}
		p.emit("rpc_error", result{"requestId": req.RequestID, "requestType": req.Type, "code": strings.ToLower(code), "error": msg})
	} else {
		out["requestId"] = req.RequestID
		p.emit(strings.TrimSuffix(req.Type, ".request")+".response", out)
	}
	return true
}
