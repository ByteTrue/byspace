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
	rows     []result
	expires  time.Time
	failures int
	cancel   context.CancelFunc
	waiters  []func([]result)
}

func (a *access) configureUsage(live *config.Live) {
	v, _ := live.Value("daemon.usage.sources")
	if a.usage == nil {
		a.usage = map[string]*usageSource{}
	}
	for id := range usageLabels {
		if object(a.clientSettings["usage"])["enabled"] == true && slices.Contains(array(v), any(id)) {
			if a.usage[id] == nil {
				a.usage[id] = &usageSource{}
			}
		} else if old := a.usage[id]; old != nil {
			delete(a.usage, id)
			if old.cancel != nil {
				old.cancel()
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
		if agent != nil && !matchesUsage(id, str(agent["provider"]), str(agent["model"])) {
			continue
		}
		if r.ReportIDs != nil && !slices.ContainsFunc(s.rows, func(row result) bool { return slices.Contains(r.ReportIDs, str(row["id"])) }) {
			continue
		}
		remaining++
		a.readUsage(id, s, r.ForceRefresh, func(rows []result) {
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

func (a *access) readUsage(id string, s *usageSource, force bool, reply func([]result)) {
	if !force && id == "antigravity" {
		if len(s.rows) == 0 {
			s.rows = []result{usageRow(id, "", "", result{"status": "not_fetched"})}
		}
		reply(s.rows)
		return
	}
	if !force && time.Now().Before(s.expires) {
		reply(s.rows)
		return
	}
	if len(s.waiters) >= 64 || a.sessions.ctx.Err() != nil {
		reply([]result{usageFailure(id, "Usage source busy")})
		return
	}
	s.waiters = append(s.waiters, reply)
	if len(s.waiters) > 1 {
		return
	}
	ctx, cancel := context.WithTimeout(a.sessions.ctx, 5*time.Second)
	s.cancel = cancel
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		rows := fetchUsage(ctx, a.home, id)
		if ctx.Err() == context.DeadlineExceeded {
			rows = []result{usageFailure(id, "Usage request timed out")}
		}
		cancel()
		a.mu.Lock()
		defer a.mu.Unlock()
		s.cancel = nil
		ttl := 5 * time.Minute
		if len(rows) == 1 && object(rows[0]["report"])["status"] == "error" {
			ttl = min(ttl, 30*time.Second<<min(s.failures, 4))
			s.failures++
			// Keep the selected report ID on transient failure. Never carry a
			// snapshot across sign-out, account changes, or source revocation.
			if len(s.rows) > 0 && rows[0]["id"] == id+":default" {
				failure := rows[0]
				rows = nil
				for _, previous := range s.rows {
					failed := maps.Clone(failure)
					failed["id"], failed["account"] = previous["id"], previous["account"]
					if object(previous["report"])["status"] == "available" {
						failed["lastSuccessful"] = result{"report": previous["report"], "fetchedAt": previous["fetchedAt"]}
					} else if previous["lastSuccessful"] != nil {
						failed["lastSuccessful"] = previous["lastSuccessful"]
					}
					rows = append(rows, failed)
				}
			}
		} else {
			s.failures = 0
		}
		s.rows = rows
		s.expires = time.Now().Add(ttl)
		for _, fn := range s.waiters {
			fn(rows)
		}
		s.waiters = nil
	}()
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
