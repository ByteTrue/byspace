package daemon

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/config"
)

var usageLabels = map[string]string{
	"claude":          "Claude",
	"codex":           "Codex",
	"copilot":         "GitHub Copilot",
	"cursor":          "Cursor",
	"grok":            "Grok",
	"kimi":            "Kimi",
	"minimax":         "MiniMax",
	"omp":             "Oh My Pi",
	"opencode-go":     "OpenCode Go",
	"openrouter-host": "OpenRouter",
	"zai":             "Z.ai",
	"antigravity":     "Antigravity",
	"mistral-vibe":    "Mistral Vibe",
	"muse":            "Muse Code",
}

func Usage(ctx context.Context, home string, r AccessRequest) (result, error) {
	out, err := exchange(ctx, request{Action: "access", Home: home, Access: r})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errors.New("DAEMON_OFFLINE: usage requires a running daemon")
	}
	if rows, _ := out["reports"].([]any); r.ReportIDs != nil && len(rows) == 0 {
		return nil, errors.New("REPORT_NOT_FOUND: unknown usage report")
	}
	return out, nil
}

// A daemon's isolated provider profiles belong to its primary owner. A grant
// enables exactly one built-in reader, never a path, command, URL or credential.
type usageSource struct {
	codexHome               string
	accountID               string
	source, instance, label string
	rows                    []result
	expires                 time.Time
	failures                int
	cancel                  context.CancelFunc
	waiters                 []func([]result)
}

func (a *access) configureUsage(live *config.Live) {
	v, _ := live.Value("daemon.usage.sources")
	if a.usage == nil {
		a.usage = map[string]*usageSource{}
	}
	next := map[string]*usageSource{}
	if object(a.clientSettings["usage"])["enabled"] == true {
		for _, raw := range array(v) {
			id := str(raw)
			// Usage readers have no grant for a custom API endpoint.
			if cfg := object(a.sessions.instances[id]); profileEndpoint(cfg) != "" || explicitCredential(cfg) {
				continue
			}
			source, label := id, usageLabels[id]
			if spec, err := a.codexSpecFor(id); err == nil {
				if spec.path != "" {
					continue
				}
				source = "codex"
				label = "Codex"
			} else if tool, cfg, ok := a.resolveTool(id); ok {
				// OMP can be an explicit usage source without enabling it for chat.
				if cfg["command"] != nil || len(object(cfg["env"])) != 0 || !supportedToolSettings(tool.id, cfg) || object(a.sessions.instances[id])["enabled"] == false {
					continue
				}
				source, label = tool.id, tool.label
			} else if registeredProvider(id) {
				continue
			}
			if usageLabels[source] == "" {
				continue
			}
			if name := str(object(a.sessions.instances[id])["label"]); name != "" {
				label = name
			}
			old := a.usage[id]
			var dir string
			if source == "codex" {
				dir = customDirectory(object(a.sessions.instances[id]))
				if a.managedCodex(id) {
					dir = profileHome(a.home, id, object(a.sessions.instances[id]))
				}
			}
			if old == nil || old.source != source || old.label != label || old.codexHome != dir {
				old = &usageSource{source: source, instance: id, label: label, codexHome: dir}
			}
			next[id] = old
		}
	}
	for id, old := range a.usage {
		if next[id] != old && old.cancel != nil {
			old.cancel()
		}
	}
	changed := !maps.Equal(a.usage, next)
	a.usage = next
	// The public config exposes the policy, never the list of local grants.
	// Reannounce it to the owner even when only that private list changed.
	if changed {
		for p := range a.peers {
			if p.wants("status.daemon_config_changed") && a.usageAllowed(p) {
				p.emitEvent("status.daemon_config_changed", "status", result{"status": "daemon_config_changed", "config": a.profileSettingsFor(p)})
			}
		}
	}
}

func (a *access) ownerUsage(r AccessRequest) result {
	done := make(chan result, 1)
	a.mu.Lock()
	rows := []result{}
	a.listUsage(nil, r, func(row result) { rows = append(rows, row) }, func(err string) {
		if err != "" {
			done <- result{"error": err}
		} else {
			done <- result{"reports": rows}
		}
	})
	a.mu.Unlock()
	return <-done
}

// COMPAT(providerUsageList): original SDK clients request the entire list
// in one frame. Reuse the same grants, cache and manual-refresh rules.
func (a *access) providerUsageList(p *peer, requestID string) {
	grants := maps.Clone(a.usage)
	providers := []result{}
	oldest := ""
	a.listUsage(p, AccessRequest{}, func(row result) {
		if at := str(row["fetchedAt"]); oldest == "" || at < oldest {
			oldest = at
		}
		report := object(row["report"])
		if report["status"] == "not_fetched" {
			return
		}
		name := str(row["sourceLabel"])
		if label := str(object(row["account"])["label"]); label != "" {
			name += " (" + label + ")"
		}
		provider := result{"providerId": row["sourceId"], "displayName": name, "status": report["status"], "planLabel": nil, "error": nil}
		for _, key := range []string{"windows", "balances", "details"} {
			provider[key] = []result{}
			if report["status"] == "available" && report[key] != nil {
				provider[key] = report[key]
			}
		}
		switch report["status"] {
		case "available":
			provider["planLabel"] = report["planLabel"]
		case "error":
			provider["error"] = report["error"]
		case "unavailable":
			provider["error"] = legacyUsageProblem(object(report["problem"]))
		}
		providers = append(providers, provider)
	}, func(problem string) {
		if !a.peers[p] {
			return
		}
		// A slow source may finish after an earlier source was revoked.
		if !a.usageAllowed(p) || !maps.Equal(grants, a.usage) {
			problem = "Usage access denied"
		}
		if problem != "" {
			p.emit("rpc_error", result{"requestId": requestID, "requestType": "provider.usage.list.request", "code": "provider_usage_list_failed", "error": problem})
			return
		}
		if oldest == "" {
			oldest = nowISO()
		}
		p.emit("provider.usage.list.response", result{"requestId": requestID, "fetchedAt": oldest, "providers": providers})
	})
}

func legacyUsageProblem(problem result) string {
	remedy := "Sign in again."
	if tool := str(problem["refreshedBy"]); tool != "" {
		remedy = "Run " + tool + " to refresh it."
	}
	switch problem["kind"] {
	case "rejected":
		return fmt.Sprintf("Login rejected (HTTP %v). %s", problem["status"], remedy)
	case "expired":
		ago := "just now"
		if expiry, err := time.Parse(time.RFC3339Nano, str(problem["expiresAt"])); err == nil {
			elapsed := time.Since(expiry)
			switch {
			case elapsed >= 24*time.Hour:
				ago = fmt.Sprintf("%dd ago", elapsed/(24*time.Hour))
			case elapsed >= time.Hour:
				ago = fmt.Sprintf("%dh ago", elapsed/time.Hour)
			case elapsed >= time.Minute:
				ago = fmt.Sprintf("%dm ago", elapsed/time.Minute)
			}
		}
		return "Login expired " + ago + ". " + remedy
	}
	return str(problem["detail"])
}

func (a *access) usageFrame(p *peer, r AccessRequest) {
	a.listUsage(p, r, func(row result) { p.emit("usage.list_reports.update", result{"requestId": r.RequestID, "report": row}) }, func(err string) {
		if a.peers[p] {
			p.emit("usage.list_reports.response", result{"requestId": r.RequestID, "error": nullable(err)})
		}
	})
}
func (a *access) usageAllowed(p *peer) bool {
	return p == nil || a.peers[p] && p.account == a.data.Accounts[0].ID && a.caller(p).can("daemon.read")
}

func (a *access) listUsage(p *peer, r AccessRequest, emit func(result), done func(string)) {
	if !a.usageAllowed(p) {
		done("Usage access denied")
		return
	}
	if object(a.clientSettings["usage"])["enabled"] != true {
		done("Usage is off on this host.")
		return
	}
	if r.AgentID != "" && r.ReportIDs != nil {
		done("agentId and reportIds cannot be combined")
		return
	}
	var agent result
	if r.AgentID != "" {
		var err error
		agent, err = a.loadAgent(r.AgentID)
		if err != nil {
			done("Unknown agent: " + r.AgentID)
			return
		}
	}
	remaining := 1
	problem := ""
	finish := func() {
		remaining--
		if remaining == 0 {
			done(problem)
		}
	}
	for id, s := range a.usage {
		if agent != nil && !a.usageMatch(s, agent) {
			continue
		}
		if r.ReportIDs != nil && !slices.ContainsFunc(s.rows, func(row result) bool { return slices.Contains(r.ReportIDs, str(row["id"])) }) {
			continue
		}
		remaining++
		a.readUsage(s, r.ForceRefresh, func(rows []result) {
			if !a.usageAllowed(p) || s != a.usage[id] {
				problem = "Usage access revoked"
			} else {
				for _, row := range rows {
					if r.ReportIDs == nil || slices.Contains(r.ReportIDs, str(row["id"])) {
						emit(row)
					}
				}
			}
			finish()
		})
	}
	finish()
}

func (a *access) readUsage(s *usageSource, force bool, reply func([]result)) {
	id := s.source
	if !force && id == "antigravity" {
		if len(s.rows) == 0 {
			s.rows = []result{s.decorate(usageRow(id, "", "", result{"status": "not_fetched"}))}
		}
		reply(s.rows)
		return
	}
	if !force && time.Now().Before(s.expires) {
		reply(s.rows)
		return
	}
	if len(s.waiters) >= 64 || a.sessions.ctx.Err() != nil {
		reply([]result{s.decorate(usageFailure(id, "Usage source busy"))})
		return
	}
	s.waiters = append(s.waiters, reply)
	if len(s.waiters) > 1 {
		return
	}
	profile := toolHome(a.home, s.instance)
	if id == "codex" {
		profile = s.codexHome
	}
	ctx, cancel := context.WithTimeout(a.sessions.ctx, 5*time.Second)
	s.cancel = cancel
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		var accountID string
		rows := fetchUsage(ctx, a.home, id, s.instance, profile, &accountID)
		if ctx.Err() == context.DeadlineExceeded {
			rows = []result{usageFailure(id, "Usage request timed out")}
		}
		cancel()
		for _, row := range rows {
			s.decorate(row)
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		s.cancel = nil
		ttl := 5 * time.Minute
		if slices.ContainsFunc(rows, func(row result) bool { return object(row["report"])["status"] == "error" }) {
			ttl = min(ttl, 30*time.Second<<min(s.failures, 4))
			s.failures++
			// Keep the selected report ID on transient failure. Never carry a
			// snapshot across sign-out, account changes, or source revocation.
			if len(s.rows) > 0 && len(rows) == 1 && rows[0]["id"] == s.reportID(id+":default") {
				failure := rows[0]
				rows = nil
				for _, previous := range s.rows {
					failed := maps.Clone(failure)
					failed["id"], failed["account"] = previous["id"], previous["account"]
					rows = append(rows, failed)
				}
			}
			retainUsageSnapshots(rows, s.rows)
		} else {
			s.failures = 0
			s.accountID = accountID
		}
		s.rows = rows
		s.expires = time.Now().Add(ttl)
		for _, fn := range s.waiters {
			fn(rows)
		}
		s.waiters = nil
	}()
}

func retainUsageSnapshots(rows, previous []result) {
	for _, row := range rows {
		if object(row["report"])["status"] != "error" {
			continue
		}
		for _, old := range previous {
			if old["id"] != row["id"] {
				continue
			}
			if object(old["report"])["status"] == "available" {
				row["lastSuccessful"] = result{"report": old["report"], "fetchedAt": old["fetchedAt"]}
			} else if old["lastSuccessful"] != nil {
				row["lastSuccessful"] = old["lastSuccessful"]
			}
			break
		}
	}
}

func (s *usageSource) reportID(id string) string {
	if s.instance == s.source {
		return id
	}
	return fmt.Sprintf("%s:%x", s.source, sha256.Sum256([]byte(s.instance+"\x00"+id)))
}
func (s *usageSource) decorate(row result) result {
	row["id"] = s.reportID(str(row["id"]))
	if registeredProvider(s.instance) || s.instance != s.source {
		row["providerInstances"] = []result{{"id": s.instance, "label": s.label}}
	}
	return row
}
func (a *access) usageMatch(s *usageSource, agent result) bool {
	provider := str(agent["provider"])
	if provider == s.instance {
		return true
	}
	// Model hints alone are insufficient to expose another profile's balance.
	// A model hint may only select an explicitly granted host-wide source.
	if s.instance != s.source || registeredProvider(s.source) {
		return false
	}
	if tool, _, ok := a.resolveTool(provider); ok {
		provider = tool.id
	}
	return matchesUsage(s.source, provider, str(agent["model"]))
}
func matchesUsage(id, provider, model string) bool {
	if provider == id {
		return true
	}
	prefix, _, ok := strings.Cut(model, "/")
	if !ok {
		return false
	}
	if prefix == "openrouter" {
		return id == "openrouter-host" && slices.Contains([]string{"opencode", "pi", "omp"}, provider)
	}
	if provider == "pi" {
		return id == "claude" && prefix == "anthropic" || id == "codex" && prefix == "openai-codex"
	}
	if provider != "opencode" {
		return false
	}
	switch prefix {
	case "github-copilot", "github-copilot-enterprise":
		return id == "copilot"
	case "grok", "xai":
		return id == "grok"
	case "kimi", "kimi-for-coding":
		return id == "kimi"
	case "minimax", "minimax-cn", "minimax-coding-plan", "minimax-cn-coding-plan":
		return id == "minimax"
	case "zai", "zai-coding-plan", "zhipuai", "zhipuai-coding-plan":
		return id == "zai"
	case "openai":
		return id == "codex"
	case "opencode-go":
		return id == "opencode-go"
	}
	return false
}

func usageRow(id, key, label string, report result) result {
	if key != "" {
		key = fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	} else {
		key = "default"
	}
	entry := result{"id": id + ":" + key, "account": result{"label": label}, "sourceId": id, "sourceLabel": usageLabels[id], "fetchedAt": nowISO(), "report": report}
	if id == "antigravity" {
		entry["refresh"] = "manual"
	}
	if report["status"] == "available" {
		entry["successfulAt"] = entry["fetchedAt"]
	}
	return entry
}

func usageFailure(id, reason string) result {
	return usageRow(id, "", "", result{"status": "error", "error": reason})
}

func noQuota(reason string) result {
	return result{"status": "unavailable", "problem": result{"kind": "no_quota", "detail": reason}}
}
