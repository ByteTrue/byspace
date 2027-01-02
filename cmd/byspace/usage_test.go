package main_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func usageList(f *fixture, args ...string) []record {
	f.Helper()
	b, e := f.cmd(append([]string{"usage", "ls"}, args...)...).CombinedOutput()
	var rows []record
	if e != nil || json.Unmarshal(b, &rows) != nil || rows == nil {
		f.Fatalf("usage ls: %v %s", e, b)
	}
	return rows
}

func TestUsageGrantChangeNotifiesOwner(t *testing.T) {
	f, addr := startPrivate(t)
	f.ok("daemon", "config", "set", "daemon.usage.sources", `["claude"]`)
	f.ok("reload")
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	sub := rpc(t, c, record{"type": "session.events.set_subscription.request", "events": []string{"status.daemon_config_changed"}}, "session.events.set_subscription.response")
	f.ok("daemon", "config", "unset", "daemon.usage.sources")
	f.ok("reload")
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	out := receive(t, c)["message"].(record)["payload"].(record)
	if out["status"] != "daemon_config_changed" || out["subscriptionId"] != sub["subscriptionId"] {
		t.Fatal(out)
	}
}

func TestUsageGrants(t *testing.T) {
	f, addr := startPrivate(t)
	if len(usageList(f)) != 0 {
		t.Fatal("implicit source access")
	}
	f.ok("daemon", "config", "set", "daemon.usage.sources", `["claude","copilot","cursor","grok","kimi","minimax","opencode-go","openrouter-host","zai","mistral-vibe"]`)
	f.ok("reload")
	rows := usageList(f, "--refresh")
	if len(rows) != 10 {
		t.Fatal(rows)
	}
	for _, row := range rows {
		if row["report"].(record)["status"] != "unavailable" {
			t.Fatal(row)
		}
	}
	c, _ := invited(t, addr, f.ok("access", "invite", "--account", "visitor", "--role", "collaborator")["token"])
	if got := rpc(t, c, record{"type": "usage.list_reports.request"}, "usage.list_reports.response"); got["error"] == nil {
		t.Fatal("collaborator saw owner usage")
	}
	f.ok("daemon", "config", "unset", "daemon.usage.sources")
	f.ok("reload")
	if len(usageList(f)) != 0 {
		t.Fatal("stale grant")
	}
}

func usageFixture(t *testing.T) (*fixture, string) {
	f := isolated(t)
	f.env = append(f.env, "UNRELATED_BYSPACE_TEST=1")
	root := filepath.Dir(f.home)
	if b, e := exec.Command("go", "build", "-o", filepath.Join(root, "fixture"), "./testdata/usage").CombinedOutput(); e != nil {
		t.Fatalf("%v: %s", e, b)
	}
	for _, name := range []string{"codex", "muse", "agy", "omp"} {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if e := os.Link(filepath.Join(root, "fixture"), filepath.Join(root, name)); e != nil {
			t.Fatal(e)
		}
	}
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	f.ok("daemon", "config", "set", "daemon.usage.sources", `["codex","muse","antigravity","omp"]`)
	addr := f.ok("start")["listen"].(string)
	t.Cleanup(func() { f.cmd("stop").Run() })
	return f, addr
}

func TestProviderUsageList(t *testing.T) {
	f, addr := usageFixture(t)
	c, info := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	if info["features"].(record)["providerUsageList"] != true {
		t.Fatal("SDK cannot list provider usage")
	}
	req := record{"type": "provider.usage.list.request"}
	rows := rpc(t, c, req, "provider.usage.list.response")
	if rows["fetchedAt"] == nil || len(rows["providers"].([]any)) != 3 {
		t.Fatal("must omit providers not yet fetched", rows)
	}
	want := map[string]float64{"codex": 42, "omp": 21, "muse": 45}
	for _, raw := range rows["providers"].([]any) {
		row := raw.(record)
		id := row["providerId"].(string)
		if row["displayName"] == "" || row["status"] != "available" || row["windows"].([]any)[0].(record)["usedPct"] != want[id] {
			t.Fatal(row)
		}
		delete(want, id)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
	other, _ := invited(t, addr, f.ok("access", "invite", "--account", "visitor", "--role", "collaborator")["token"])
	if rpc(t, other, req, "rpc_error")["code"] != "provider_usage_list_failed" {
		t.Fatal("collaborator saw legacy usage")
	}
	f.ok("daemon", "config", "unset", "daemon.usage.sources")
	if got := rpc(t, c, req, "provider.usage.list.response"); len(got["providers"].([]any)) != 0 {
		t.Fatal("revoked usage still visible", got)
	}
}

func TestUsageWindows(t *testing.T) {
	f, _ := usageFixture(t)
	rows := usageList(f)
	if len(rows) != 4 {
		t.Fatal(rows)
	}
	for _, row := range rows {
		id := row["id"].(string)
		if row["sourceId"] == "antigravity" && row["report"].(record)["status"] != "not_fetched" {
			t.Fatal(row)
		}
		cached := f.ok("usage", "inspect", id)
		if cached["fetchedAt"] != row["fetchedAt"] {
			t.Fatal("list bypassed cache", cached)
		}
		next := f.ok("usage", "inspect", id, "--refresh")
		report := next["report"].(record)
		if report["status"] != "available" || next["fetchedAt"] == row["fetchedAt"] {
			t.Fatal(next)
		}
		win := report["windows"].([]any)[0].(record)
		pct := map[string]float64{"codex": 42, "omp": 21, "antigravity": 25, "muse": 45}
		if win["usedPct"] != pct[row["sourceId"].(string)] || win["resetsAt"] != "2031-01-01T00:00:00Z" {
			t.Fatal(win)
		}
	}
}

// A single failed command must still answer the requested opaque report ID.
func TestUsageRefreshFailure(t *testing.T) {
	f, _ := usageFixture(t)
	for _, row := range usageList(f) {
		if row["sourceId"] != "omp" {
			continue
		}
		if err := os.WriteFile(filepath.Join(f.home, "omp", "slow"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		id := row["id"].(string)
		next := f.ok("usage", "inspect", id, "--refresh")
		if next["report"].(record)["status"] != "error" || next["lastSuccessful"].(record)["fetchedAt"] != row["fetchedAt"] {
			t.Fatal(next)
		}
		if f.ok("status")["localDaemon"] != "running" {
			t.Fatal("daemon failed")
		}
		return
	}
	t.Fatal("missing OMP")
}

func TestUsageAccountRejection(t *testing.T) {
	f, addr := usageFixture(t)
	var old string
	for _, row := range usageList(f) {
		if row["sourceId"] == "omp" {
			old = row["id"].(string)
		}
	}
	if err := os.WriteFile(filepath.Join(f.home, "omp", "accounts"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	ids := map[string]any{}
	for _, row := range usageList(f, "--refresh") {
		if row["sourceId"] != "omp" {
			continue
		}
		if row["lastSuccessful"] != nil || row["id"] == old {
			t.Fatal("previous account leaked", row)
		}
		problem := row["report"].(record)["problem"].(record)
		ids[problem["kind"].(string)] = row["id"]
	}
	if ids["expired"] == nil || ids["rejected"] == nil || ids["expired"] == ids["rejected"] {
		t.Fatal(ids)
	}
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	legacy := rpc(t, c, record{"type": "provider.usage.list.request"}, "provider.usage.list.response")
	reasons := map[string]bool{}
	for _, raw := range legacy["providers"].([]any) {
		row := raw.(record)
		if row["providerId"] == "omp" {
			reason, _ := row["error"].(string)
			if !strings.HasSuffix(reason, "Run omp to refresh it.") || len(row["windows"].([]any)) != 0 {
				t.Fatal(row)
			}
			reasons[reason] = true
		}
	}
	if len(reasons) != 2 || !reasons["Login rejected (HTTP 403). Run omp to refresh it."] {
		t.Fatal(reasons)
	}
	if b, e := f.cmd("usage", "inspect", old).CombinedOutput(); e == nil {
		t.Fatalf("Old account still visible: %s", b)
	}
}

func TestUsageObservation(t *testing.T) {
	f, addr := usageFixture(t)
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	watch, info := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	if info["features"].(record)["usageReportUpdates"] != true {
		t.Fatal("usage clients cannot subscribe without the capability")
	}
	sub := rpc(t, watch, record{"type": "session.events.set_subscription.request", "events": []string{"status.usage_report_changed"}}, "session.events.set_subscription.response")
	var original record
	for _, row := range usageList(f) {
		if row["sourceId"] == "codex" {
			original = row
		}
	}
	created := toolConversation(t, owner, "codex", "check")
	if created["agent"] == nil {
		t.Fatal(created)
	}
	id := created["agent"].(record)["id"].(string)
	awaitProvider(t, owner, id, "idle")
	rows := usageList(f, "--agent", id)
	if len(rows) != 1 || rows[0]["id"] != original["id"] {
		t.Fatal(rows)
	}
	windows := rows[0]["report"].(record)["windows"].([]any)
	// A partial live event must retain the other limits from the initial snapshot.
	want := map[string]float64{"five_hour": 63, "weekly": 74, "individual_limit": 33, "limit:review:3600s": 19}
	for _, raw := range windows {
		window := raw.(record)
		key := window["id"].(string)
		if pct, ok := want[key]; !ok || window["usedPct"] != pct {
			t.Fatal(window)
		}
		delete(want, key)
	}
	if len(want) != 0 {
		t.Fatal("missing quota windows", want)
	}
	event := receive(t, watch)["message"].(record)["payload"].(record)
	if event["subscriptionId"] == nil || event["subscriptionId"] != sub["subscriptionId"] || event["status"] != "usage_report_changed" || event["report"].(record)["id"] != original["id"] {
		t.Fatal(event)
	}
	if got := usageList(f, "--agent", id, "--refresh")[0]["report"].(record)["windows"].([]any)[0].(record)["usedPct"]; got != 42.0 {
		t.Fatal(got)
	}
	f.ok("daemon", "config", "unset", "daemon.usage.sources")
	f.ok("reload")
	if m := message(t, owner, id, "again", "next", "queue"); m["accepted"] != true {
		t.Fatal(m)
	}
	awaitProvider(t, owner, id, "idle")
	if len(usageList(f)) != 0 {
		t.Fatal("event resurrected a revoked grant")
	}
	rpc(t, watch, record{"type": "ping"}, "pong")
}

func TestUsageInstances(t *testing.T) {
	f, addr := usageFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"work": record{"extends": "codex", "label": "Work"}}}}, "set_daemon_config_response")
	if len(usageList(f)) != 4 {
		t.Fatal("implicit instance access")
	}
	f.ok("daemon", "config", "set", "daemon.usage.sources", `["codex","work"]`)
	f.ok("reload")
	rows := usageList(f)
	if len(rows) != 2 || rows[0]["id"] == rows[1]["id"] {
		t.Fatal(rows)
	}
	created := toolConversation(t, c, "work", "hello")
	if created["agent"] == nil {
		t.Fatal(created)
	}
	id := created["agent"].(record)["id"].(string)
	awaitProvider(t, c, id, "idle")
	selected := usageList(f, "--agent", id)
	if len(selected) != 1 || selected[0]["providerInstances"].([]any)[0].(record)["label"] != "Work" {
		t.Fatal(selected)
	}
	for _, row := range usageList(f) {
		want := 42.0
		if row["id"] == selected[0]["id"] {
			want = 63
		}
		if row["report"].(record)["windows"].([]any)[0].(record)["usedPct"] != want {
			t.Fatal(row)
		}
	}
	settings := record{"codexHome": record{"mode": "managed"}}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"work": record{"instanceSettings": settings}}}}, "set_daemon_config_response")
	if fresh := usageList(f, "--agent", id); len(fresh) != 1 || fresh[0]["report"].(record)["windows"].([]any)[0].(record)["usedPct"] != 42.0 {
		t.Fatal("previous profile usage survived home change", fresh)
	}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"removeProviders": []string{"work"}}}, "set_daemon_config_response")
	if len(usageList(f)) != 1 {
		t.Fatal("stale removed instance")
	}
}
