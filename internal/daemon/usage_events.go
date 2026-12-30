package daemon

import (
	"maps"
	"math"
	"net/url"
	"slices"
	"strings"
)

// Called under access.mu. Observations never initiate a fetch. Only the same
// live grant and profile can update the account selected when the turn began.
func (r *agentRun) observeQuota(source string, update result) {
	provider := str(r.agent["provider"])
	s := r.a.usage[provider]
	if s == nil || s != r.usageGrant || len(s.rows) != 1 || update["status"] != "available" {
		return
	}
	old := s.rows[0]
	if old["sourceId"] != source || old["id"] != r.usageReport {
		return
	}
	current := object(old["report"])
	failed := current["status"] == "error"
	if failed {
		current = object(object(old["lastSuccessful"])["report"])
	}
	if current["status"] != "available" {
		return
	}
	report := maps.Clone(current)
	changed := false
	for _, key := range []string{"windows", "balances"} {
		items, _ := report[key].([]result)
		changes, _ := update[key].([]result)
		if len(changes) == 0 {
			continue
		}
		items = slices.Clone(items)
		for _, item := range changes {
			i := slices.IndexFunc(items, func(v result) bool { return v["id"] == item["id"] })
			if key == "balances" {
				if i < 0 {
					items = append(items, item)
				} else {
					items[i] = item
				}
			} else {
				if i < 0 || item["usedPct"] == nil {
					continue
				}
				w := maps.Clone(items[i])
				for _, k := range []string{"usedPct", "remainingPct", "tone", "resetsAt"} {
					if item[k] != nil {
						w[k] = item[k]
					}
				}
				delete(w, "runsOutAt")
				delete(w, "shortfallPct")
				items[i] = w
			}
			changed = true
		}
		report[key] = items
	}
	if plan := str(update["planLabel"]); plan != "" && plan != report["planLabel"] {
		changed = true
		report["planLabel"] = plan
	}
	if !changed {
		return
	}
	delete(report, "observedAt")
	next := maps.Clone(old)
	next["fetchedAt"] = nowISO()
	if failed {
		next["lastSuccessful"] = result{"fetchedAt": next["fetchedAt"], "report": report}
	} else {
		next["report"] = report
		next["successfulAt"] = next["fetchedAt"]
	}
	s.rows = []result{next}
	for p := range r.a.peers {
		if p.wants("status.usage_report_changed") && r.a.usageAllowed(p) {
			p.emitEvent("status.usage_report_changed", "status", result{"status": "usage_report_changed", "report": next})
		}
	}
}

// DecodeUsageObservation accepts only quota fields from a known provider
// notification. It cannot resolve accounts, grant access, or start a reader.
func DecodeUsageObservation(source string, p result) result {
	windows := []result{}
	report := result{"status": "available"}
	switch source {
	case "claude":
		info := object(p["rate_limit_info"])
		for _, spec := range []struct {
			key, id, label, short string
			secs                  int
		}{{"five_hour", "five_hour", "Session", "5h", 18000}, {"seven_day", "weekly", "Weekly", "wk", 604800}} {
			observed := object(object(info["unifiedWindows"])[spec.key])
			fraction, ok := observed["utilization"].(float64)
			if !ok && info["rateLimitType"] == spec.key {
				observed = info
				fraction, ok = observed["utilization"].(float64)
			}
			if !ok || math.IsInf(fraction*10000, 0) {
				continue
			}
			reset := ""
			if at, ok := observed["resetsAt"].(float64); ok {
				reset = instant(at * 1000)
			}
			w := quotaWindow(spec.id, spec.label, math.Round(fraction*10000)/100, spec.secs, reset)
			w["shortLabel"] = spec.short
			windows = append(windows, w)
		}
	case "codex":
		limits := object(p["rateLimits"])
		for _, slot := range []string{"primary", "secondary"} {
			w := durationQuota(object(limits[slot]), false, slot)
			if w == nil {
				continue
			}
			if id := strings.TrimSpace(str(limits["limitId"])); id != "" && id != "codex" {
				name := strings.TrimSpace(str(limits["limitName"]))
				if name == "" {
					name = id
				}
				w["id"] = "limit:" + strings.ReplaceAll(url.QueryEscape(id), "+", "%20") + ":" + str(w["id"])
				w["label"] = name + " · " + str(w["label"])
				w["summary"] = false
			}
			windows = append(windows, w)
		}
		individual := object(limits["individualLimit"])
		used, ok := individual["usedPercent"].(float64)
		if !ok {
			if rem, valid := individual["remainingPercent"].(float64); valid {
				used, ok = max(0, min(100, 100-rem)), true
			}
		}
		if ok {
			reset := ""
			if at, valid := individual["resetsAt"].(float64); valid {
				reset = instant(at * 1000)
			}
			windows = append(windows, quotaWindow("individual_limit", "Individual spend limit", used, 0, reset))
		}
		if n, ok := usageNumber(object(limits["credits"])["balance"]); ok {
			tone := "ok"
			if n <= 0 {
				tone = "danger"
			}
			report["balances"] = []result{{"id": "credits", "label": "Credits", "remaining": n, "unit": "credits", "tone": tone}}
		}
		report["planLabel"] = str(limits["planType"])
	default:
		return nil
	}
	report["windows"] = windows
	return report
}
