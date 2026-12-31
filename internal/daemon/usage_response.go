package daemon

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"
)

// DecodeUsageResponse translates a vendor's usage response, never its login
// store. There is deliberately no network transport or credential lookup here.
// Status zero means that no authorized transport is available on this host.
func DecodeUsageResponse(source string, status int, body []byte) result {
	if status == 0 {
		return noQuota("This host cannot query " + usageLabels[source] + " usage. No usage data was retrieved.")
	}
	if status == 401 || status == 403 {
		return result{"status": "unavailable", "problem": result{"kind": "rejected", "status": status}}
	}
	if status < 200 || status >= 300 {
		return result{"status": "error", "error": fmt.Sprintf("Usage request failed (%d)", status)}
	}
	var data result
	if len(body) > 4<<20 || json.Unmarshal(body, &data) != nil || data == nil {
		return malformedQuota()
	}
	windows, balances, details := []result{}, []result{}, []result{}
	out := result{"status": "available"}
	add := func(id, label string, pct float64, reset string) result {
		w := quotaWindow(id, label, pct, 0, reset)
		windows = append(windows, w)
		return w
	}
	detail := func(id, label, value string) {
		if value != "" {
			details = append(details, result{"id": id, "label": label, "value": value})
		}
	}
	switch source {
	case "claude":
		for _, v := range []struct {
			key, id, label, short string
			secs                  int
		}{
			{"five_hour", "five_hour", "Session", "5h", 18000}, {"seven_day", "weekly", "Weekly", "wk", 604800},
			{"seven_day_opus", "weekly_model_opus", "Weekly · Opus", "Opus", 604800}, {"seven_day_omelette", "weekly_model_omelette", "Weekly · Omelette", "Omelette", 604800},
		} {
			row := object(data[v.key])
			if pct, ok := usageNumber(row["utilization"]); ok {
				w := add(v.id, v.label, pct, str(row["resets_at"]))
				w["durationSeconds"] = v.secs
				w["shortLabel"] = v.short
			}
		}
		extra := object(data["extra_usage"])
		spent, sok := usageNumber(extra["used_credits"])
		total, tok := usageNumber(extra["monthly_limit"])
		if sok && tok && total > 0 {
			if extra["is_enabled"] != false && len(windows) == 0 {
				add("extra_usage_monthly", "Monthly spend", spent/total*100, "")["shortLabel"] = "mo"
			}
			if extra["currency"] == "USD" {
				balances = append(balances, result{"id": "extra_usage_monthly", "label": "Extra usage", "unit": "usd", "used": spent / 100, "limit": total / 100, "remaining": math.Max(0, total-spent) / 100})
			}
		}
	case "copilot":
		out["planLabel"] = str(data["copilot_plan"])
		reset := str(data["quota_reset_date_utc"])
		if reset == "" {
			reset = str(data["quota_reset_date"])
		}
		detail("reset", "Quota reset", str(data["quota_reset_date"]))
		for _, v := range [][2]string{{"premium_interactions", "Premium requests"}, {"chat", "Chat credits"}, {"completions", "Inline completions"}} {
			row := object(object(data["quota_snapshots"])[v[0]])
			total, known := usageNumber(row["entitlement"])
			if row["unlimited"] == true || known && total == 0 || !known && row["has_quota"] == false {
				continue
			}
			if pct, ok := usageNumber(row["percent_remaining"]); ok {
				add(v[0], v[1], min(100, max(0, 100-pct)), reset)
			}
			if remaining, ok := usageNumber(row["remaining"]); ok && known && v[0] == "premium_interactions" {
				detail("premium_remaining", "Premium requests remaining", fmt.Sprintf("%g / %g", math.Max(0, remaining), total))
			}
		}
	case "cursor":
		plan := object(data["planUsage"])
		reset := str(data["billingCycleEnd"])
		if n, ok := usageNumber(data["billingCycleEnd"]); ok {
			if math.Abs(n) < 1e10 {
				n *= 1000
			}
			reset = instant(n)
		}
		for _, v := range [][3]string{{"totalPercentUsed", "plan_usage", "Total"}, {"autoPercentUsed", "cursor_usage", "Cursor"}, {"apiPercentUsed", "third_party_usage", "Third Party"}} {
			if pct, ok := usageNumber(plan[v[0]]); ok {
				add(v[1], v[2], pct, reset)["summary"] = v[1] == "plan_usage"
			}
		}
		if len(windows) == 0 && plan != nil {
			b := result{"id": "plan_usage", "label": "Plan usage", "unit": "usd", "resetsAt": reset}
			for k, key := range map[string]string{"used": "totalSpend", "limit": "limit", "remaining": "remaining"} {
				if n, ok := usageNumber(plan[key]); ok {
					b[k] = n / 100
				}
			}
			balances = append(balances, b)
		}
	case "grok":
		cfg := object(data["config"])
		if pct, ok := usageNumber(cfg["creditUsagePercent"]); ok {
			period := object(cfg["currentPeriod"])
			id, label := "period:unknown", "Current period"
			switch str(period["type"]) {
			case "USAGE_PERIOD_TYPE_WEEKLY":
				id, label = "weekly", "Weekly"
			case "USAGE_PERIOD_TYPE_MONTHLY":
				id, label = "monthly", "Monthly"
			case "":
			default:
				id, label = "period:"+str(period["type"]), str(period["type"])
			}
			add(id, label, pct, str(period["end"]))
		}
		total, tok := usageNumber(object(cfg["monthlyLimit"])["val"])
		used, uok := usageNumber(object(cfg["used"])["val"])
		if !uok {
			used, uok = usageNumber(object(data["usage"])["creditUsage"])
		}
		if tok || uok {
			b := result{"id": "credits", "label": "Credits", "unit": "credits"}
			if tok {
				b["id"], b["label"], b["limit"] = "monthly_credits", "Monthly credits", total
			}
			if uok {
				b["used"] = used
				if tok {
					b["remaining"] = math.Max(0, total-used)
				}
			}
			balances = append(balances, b)
		}
	case "kimi":
		for i, item := range append([]any{data["usage"]}, array(data["limits"])...) {
			v := object(item)
			if fields := object(v["detail"]); fields != nil {
				v = fields
			}
			total, ok := usageNumber(v["limit"])
			if !ok || total <= 0 {
				continue
			}
			used, ok := usageNumber(v["used"])
			if !ok {
				remaining, ok := usageNumber(v["remaining"])
				if !ok {
					continue
				}
				used = total - remaining
			}
			id, label := "coding_usage", "Usage limit"
			if i > 0 {
				id, label = fmt.Sprintf("coding_limit_%d", i), fmt.Sprintf("Limit %d", i)
			}
			for _, k := range []string{"name", "title", "scope"} {
				if str(v[k]) != "" {
					label = str(v[k])
					break
				}
			}
			reset := ""
			for _, k := range []string{"resetTime", "resetAt", "reset_time", "reset_at"} {
				if str(v[k]) != "" {
					reset = str(v[k])
					break
				}
			}
			add(id, label, min(100, max(0, used/total*100)), reset)
		}
	case "minimax":
		if code, _ := usageNumber(object(data["base_resp"])["status_code"]); code != 0 {
			return noQuota("No active coding plan")
		}
		for _, raw := range array(data["model_remains"]) {
			model := object(raw)
			name := str(model["model_name"])
			if name == "" {
				name = "token-plan"
			}
			for _, v := range [][3]string{{"interval", "Interval", "end_time"}, {"weekly", "Weekly", "weekly_end_time"}} {
				prefix := "current_" + v[0] + "_"
				remain, ok := usageNumber(model[prefix+"remaining_percent"])
				pct := 100 - remain
				if !ok {
					used, uok := usageNumber(model[prefix+"usage_count"])
					total, tok := usageNumber(model[prefix+"total_count"])
					if !tok || !uok || total <= 0 {
						continue
					}
					pct = used / total * 100
				}
				reset := ""
				if n, ok := usageNumber(model[v[2]]); ok && n > 0 {
					reset = instant(n)
				}
				w := add(v[0]+"_"+name, name+" · "+v[1], min(100, max(0, pct)), reset)
				w["tone"] = "ok"
				switch model[prefix+"status"] {
				case 2.0:
					w["tone"] = "danger"
				case 3.0:
					w["tone"] = "default"
				}
			}
		}
		if len(windows) == 0 {
			return noQuota("No active coding plan")
		}
	case "opencode-go":
		out["planLabel"] = "Go"
		for _, v := range [][3]string{{"rolling", "Rolling", ""}, {"weekly", "Weekly", "wk"}, {"monthly", "Monthly", "mo"}} {
			row := object(object(data["usage"])[v[0]])
			pct, ok := row["percent"].(float64)
			reset := str(row["resetsAt"])
			if _, err := time.Parse(time.RFC3339Nano, reset); err != nil || !ok || row["status"] != "ok" && row["status"] != "rate-limited" {
				return malformedQuota()
			}
			add(v[0], v[1], pct, reset)["shortLabel"] = v[2]
		}
	case "openrouter-host":
		row := object(data["data"])
		if total, ok := row["total_credits"].(float64); ok {
			used, ok := row["total_usage"].(float64)
			if !ok {
				return malformedQuota()
			}
			balances = append(balances, result{"id": "credits", "label": "Credits", "remaining": total - used, "unit": "usd", "shortLabel": ""})
		} else {
			for _, v := range [][3]string{{"daily", "Spent today (UTC)", "today"}, {"weekly", "Spent this week (UTC)", "wk"}, {"monthly", "Spent this month (UTC)", "mo"}} {
				used, ok := row["usage_"+v[0]].(float64)
				if !ok {
					return malformedQuota()
				}
				balances = append(balances, result{"id": "spend_" + v[0], "label": v[1], "shortLabel": v[2], "unit": "usd", "used": used})
			}
		}
	case "zai":
		if code, _ := usageNumber(data["code"]); data["success"] == false && (code == 401 || code == 403) {
			return DecodeUsageResponse(source, int(code), nil)
		}
		list := array(data["data"])
		if len(list) == 0 {
			return noQuota("No active coding plan")
		}
		sub := object(list[0])
		out["planLabel"] = str(sub["productName"])
		detail("status", "Status", str(sub["status"]))
		detail("valid", "Valid", str(sub["valid"]))
		detail("purchase_time", "Purchased", str(sub["purchaseTime"]))
	case "mistral-vibe":
		for _, v := range [][6]string{{"vibe_budget", "monthly", "Monthly", "mo", "extra_usage", "Extra usage"}, {"api_budget", "api_monthly", "API · Monthly", "API", "api_extra_usage", "API extra usage"}} {
			row := object(data[v[0]])
			if row == nil {
				continue
			}
			pct, ok := row["usage_percentage"].(float64)
			if !ok || pct < 0 {
				detail(v[1]+"_invalid", v[2], "Usage unavailable: invalid allowance data")
				continue
			}
			add(v[1], v[2], pct, str(row["reset_at"]))["shortLabel"] = v[3]
			if enabled, ok := row["payg_enabled"].(bool); ok {
				value := "Disabled"
				if enabled {
					value = "Enabled"
				}
				detail(v[4], v[5], value)
			}
		}
		if len(windows) == 0 {
			return noQuota("Mistral returned no valid Vibe or API allowance. Missing data is not zero usage.")
		}
	default:
		return malformedQuota()
	}
	out["windows"], out["details"], out["balances"] = windows, details, balances
	return out
}

func usageNumber(v any) (float64, bool) {
	if n, ok := v.(float64); ok {
		return n, true
	}
	n, err := strconv.ParseFloat(str(v), 64)
	return n, err == nil && !math.IsInf(n, 0) && !math.IsNaN(n)
}
