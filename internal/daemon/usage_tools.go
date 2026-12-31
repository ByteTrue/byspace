package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// Only installed tools can own sign-in. Each runs in its own BySpace profile,
// without the daemon's login environment or a workspace-controlled launch.
func fetchUsage(ctx context.Context, home, id, instance string, accountID *string) []result {
	unavailable := func(reason string) []result { return []result{usageRow(id, "", "", noQuota(reason))} }
	failed := func(reason string) []result { return []result{usageFailure(id, reason)} }
	if id == "codex" {
		c, err := startCodex(ctx, toolHome(home, instance), home, false)
		if err != nil {
			return failed("Codex app-server unavailable")
		}
		defer c.close()
		info, err := c.request("account/read", result{"refreshToken": false}, nil)
		if err != nil {
			return failed("Cannot read Codex account status")
		}
		account := object(info["account"])
		if account == nil {
			if instance == "codex" {
				return unavailable("Not signed in to Codex in this BySpace profile. A separate Codex CLI login may use another profile. To sign in interactively on this host, use byspace provider login codex with the same BySpace home.")
			}
			return unavailable("Not signed in to Codex in this BySpace provider profile.")
		}
		if account["type"] != "chatgpt" {
			return unavailable("No subscription quota for this account")
		}
		data, err := c.request("account/rateLimits/read", nil, nil)
		if err != nil {
			return failed("Cannot read Codex rate limits")
		}
		*accountID = str(data["accountId"])
		if *accountID == "" {
			*accountID = str(object(info["workspaceRouting"])["chatgptAccountId"])
		}
		label := str(account["email"])
		identity := str(info["userId"]) + "\x00" + *accountID + "\x00" + label
		return []result{usageRow(id, identity, label, codexQuota(data))}
	}
	var command string
	var args []string
	switch id {
	case "muse":
		command = "muse"
		args = []string{"serve"}
	case "omp":
		command = "omp"
		args = []string{"usage", "--json"}
	case "antigravity":
		command = "agy"
		args = []string{"usage", "--output-format", "json"}
	default:
		return []result{usageRow(id, "", "", DecodeUsageResponse(id, 0, nil))}
	}
	dir := toolHome(home, instance)
	if err := prepareToolHome(dir); err != nil {
		return failed("Usage profile unavailable")
	}
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Dir = dir
	cmd.Env = append(providerEnv(id, dir), "NO_COLOR=1")
	if cmd.Err != nil {
		return unavailable(command + " CLI not installed")
	}
	if id == "muse" {
		data, err := museUsage(ctx, cmd)
		if err != nil {
			return failed("Muse usage/read failed")
		}
		return []result{usageRow(id, "", "Muse Code", museQuota(data))}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return failed("Unable to start usage command")
	}
	const limit = 4 << 20
	stop := context.AfterFunc(ctx, func() { stdout.Close() })
	defer stop()
	raw, err := io.ReadAll(io.LimitReader(stdout, limit+1))
	if err != nil || len(raw) > limit {
		cmd.Process.Kill()
	}
	if cmd.Wait() != nil || err != nil || len(raw) > limit {
		return failed("Usage command failed")
	}
	var data result
	if json.Unmarshal(raw, &data) != nil {
		return failed("Malformed usage response")
	}
	if id == "omp" {
		return ompQuotas(data)
	}
	return []result{usageRow(id, "", "", agyQuota(data))}
}

func museUsage(ctx context.Context, cmd *exec.Cmd) (result, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	stop := context.AfterFunc(ctx, func() { out.Close() })
	defer stop()
	dec := json.NewDecoder(io.LimitReader(out, 4<<20))
	enc := json.NewEncoder(in)
	for _, req := range []result{
		{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": result{"clientInfo": result{"name": "byspace", "version": "1"}, "capabilities": result{"experimentalApi": true, "requestedCapabilities": []string{"sessionMcp", "sessionListStream"}}}},
		{"jsonrpc": "2.0", "method": "initialized", "params": result{}},
		{"jsonrpc": "2.0", "id": 2, "method": "usage/read", "params": result{}},
	} {
		if err := enc.Encode(req); err != nil {
			return nil, err
		}
		if req["id"] == nil {
			continue
		}
		for {
			var msg result
			if err := dec.Decode(&msg); err != nil {
				return nil, err
			}
			if msg["id"] == nil {
				continue
			}
			if msg["id"] != float64(req["id"].(int)) || object(msg["result"]) == nil {
				return nil, errors.New("invalid MSP reply")
			}
			if req["id"] == 2 {
				return object(msg["result"]), nil
			}
			break
		}
	}
	return nil, io.EOF
}

func instant(ms float64) string { return time.UnixMilli(int64(ms)).UTC().Format(time.RFC3339Nano) }
func quotaWindow(id, label string, pct float64, seconds int, reset string) result {
	tone := "ok"
	if pct > 90 {
		tone = "danger"
	} else if pct >= 70 {
		tone = "warning"
	}
	w := result{"id": id, "label": label, "tone": tone, "usedPct": pct, "remainingPct": math.Max(0, 100-pct), "summary": true}
	if seconds > 0 {
		w["durationSeconds"] = seconds
	}
	if reset != "" {
		w["resetsAt"] = reset
	}
	return w
}

func durationQuota(v result, muse bool, slot string) result {
	pct, ok := v["usedPercent"].(float64)
	if !ok {
		return nil
	}
	mins, _ := v["windowDurationMins"].(float64)
	seconds := int(mins * 60)
	id, label, short := "unknown_"+slot, strings.ToUpper(slot[:1])+slot[1:]+" limit", ""
	if muse && slot == "weekly" || seconds == 604800 {
		id, label, short = "weekly", "Weekly", "wk"
	} else if seconds > 0 {
		id = fmt.Sprintf("%ds", seconds)
		if seconds == 18000 {
			id = "five_hour"
		}
		for _, unit := range []struct {
			n    int
			name string
		}{{86400, "day"}, {3600, "hour"}, {60, "minute"}, {1, "second"}} {
			if seconds%unit.n == 0 {
				label = fmt.Sprintf("%d-%s", seconds/unit.n, unit.name)
				short = fmt.Sprintf("%d%s", seconds/unit.n, unit.name[:1])
				break
			}
		}
	}
	reset := ""
	if at, ok := v["resetsAt"].(float64); ok {
		reset = instant(at * 1000)
	}
	if at, ok := v["resetsAtMs"].(float64); ok {
		reset = instant(at)
	}
	w := quotaWindow(id, label, pct, seconds, reset)
	w["shortLabel"] = short
	return w
}

func malformedQuota() result { return result{"status": "error", "error": "Incomplete usage response"} }
func codexQuota(data result) result {
	limits := object(data["rateLimits"])
	if limits == nil {
		return malformedQuota()
	}
	// Match account/rateLimits/updated for credit amounts, individual spend
	// and named limits. Keep malformed primary windows distinct from no quota.
	for _, slot := range []string{"primary", "secondary"} {
		if limits[slot] != nil {
			if _, ok := object(limits[slot])["usedPercent"].(float64); !ok {
				return malformedQuota()
			}
		}
	}
	report := DecodeUsageObservation("codex", data)
	windows := report["windows"].([]result)
	// The primary snapshot is normally repeated in the per-limit map.
	primary := strings.TrimSpace(str(limits["limitId"]))
	if primary == "" {
		primary = "codex"
	}
	byID := object(data["rateLimitsByLimitId"])
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		group := object(byID[id])
		if id == "" || id == primary || str(group["limitId"]) != id {
			continue
		}
		extra := DecodeUsageObservation("codex", result{"rateLimits": group})
		for _, w := range extra["windows"].([]result) {
			if w["id"] != "individual_limit" {
				windows = append(windows, w)
			}
		}
	}
	report["windows"] = windows
	if len(windows) == 0 && report["balances"] == nil {
		return noQuota("No usage quota reported")
	}
	return report
}

func museQuota(data result) result {
	usage := object(data["usage"])
	if usage == nil {
		return noQuota("No usage quota reported")
	}
	at, ok := usage["observedAtMs"].(float64)
	w := durationQuota(object(usage["window"]), true, "window")
	weekly := durationQuota(object(usage["weekly"]), true, "weekly")
	if !ok || w == nil || weekly == nil {
		return malformedQuota()
	}
	return result{"status": "available", "observedAt": instant(at), "planLabel": str(usage["tier"]), "windows": []result{w, weekly}, "details": []result{{"id": "observed", "label": "Observed", "value": instant(at)}}}
}

func agyQuota(data result) result {
	cmd := object(data["command"])
	if data["status"] != "SUCCESS" || cmd["name"] != "usage" {
		return malformedQuota()
	}
	windows := []result{}
	for _, g := range array(object(cmd["data"])["groups"]) {
		for _, b := range array(object(g)["buckets"]) {
			bucket := object(b)
			remaining, ok := bucket["remaining_fraction"].(float64)
			if !ok || remaining < 0 || bucket["disabled"] == true {
				continue
			}
			secs := map[string]int{"weekly": 604800, "5h": 18000}[str(bucket["window"])]
			w := quotaWindow(str(bucket["id"]), str(bucket["name"])+" · "+str(bucket["window"]), math.Max(0, 1-remaining)*100, secs, str(bucket["reset_time"]))
			w["summary"] = bucket["window"] == "weekly"
			windows = append(windows, w)
		}
	}
	if len(windows) == 0 {
		return noQuota("No usage quota reported")
	}
	return result{"status": "available", "windows": windows}
}

func ompQuotas(data result) []result {
	rows := []result{}
	for _, r := range array(data["reports"]) {
		report := object(r)
		meta := object(report["metadata"])
		windows := []result{}
		for _, l := range array(report["limits"]) {
			limit := object(l)
			amt := object(limit["amount"])
			window := object(limit["window"])
			fraction, ok := amt["usedFraction"].(float64)
			if !ok {
				if remaining, ok := amt["remainingFraction"].(float64); ok {
					fraction = 1 - remaining
				} else {
					used, ok := amt["used"].(float64)
					total, _ := amt["limit"].(float64)
					if !ok || total <= 0 {
						continue
					}
					fraction = used / total
				}
			}
			if math.IsInf(fraction*100, 0) {
				continue
			}
			duration, _ := window["durationMs"].(float64)
			reset := ""
			if ms, ok := window["resetsAt"].(float64); ok {
				reset = instant(ms)
			}
			windows = append(windows, quotaWindow(str(limit["id"]), str(limit["label"]), fraction*100, int(duration/1000), reset))
		}
		label := str(report["provider"])
		key := ompAccount(label, meta)
		row := result{"status": "available", "windows": windows}
		if len(windows) == 0 {
			row = noQuota("No usage quota reported")
		}
		rows = append(rows, usageRow("omp", key, label, row))
	}
	for _, raw := range array(data["accountsWithoutUsage"]) {
		account := object(raw)
		if account["type"] != "oauth" {
			continue
		}
		problem := result{"refreshedBy": "omp"}
		if code := account["usageAuthRejected"]; code == 401.0 || code == 403.0 {
			problem["kind"], problem["status"] = "rejected", code
		} else if ms, ok := account["expires"].(float64); ok && ms <= float64(time.Now().UnixMilli()) {
			problem["kind"], problem["expiresAt"] = "expired", instant(ms)
		} else {
			continue
		}
		label := str(account["provider"])
		rows = append(rows, usageRow("omp", ompAccount(label, account), label, result{"status": "unavailable", "problem": problem}))
	}
	if len(rows) == 0 {
		if array(data["reports"]) == nil {
			return []result{usageRow("omp", "", "", malformedQuota())}
		}
		return []result{usageRow("omp", "", "", noQuota("No signed-in account reporting usage"))}
	}
	return rows
}

func ompAccount(label string, meta result) string {
	return strings.Join([]string{label, str(meta["accountId"]), str(meta["orgId"]), str(meta["projectId"]), str(meta["email"])}, "\x00")
}
