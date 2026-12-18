package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/chief"
)

const delegationTopic = "telegram:42:topic:7"

// Script the model, including a stale question racing the user's direct answer.
// Observe the actual automatic deliveries, independently of the scripted replies.
func TestChiefPiReviewsConcurrentDelegationsAfterCompaction(t *testing.T) {
	f := newChiefDelegationFixture(t)
	// Keep the short final inbox turn intact while forcing the launch brief out of context.
	writeRepoFile(t, os.Getenv("PI_CODING_AGENT_DIR"), "settings.json", `{"defaultProvider":"localtest","defaultModel":"facts","compaction":{"keepRecentTokens":128}}`)
	b := f.srv.chief
	main, err := b.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	const original = "In Test Project use two Project Builders in separate worktrees from main. On target-a set target.txt to all and verify the exact line. On review-b wait for my authorization before editing. No commits, merges or releases."
	chat := &archiveChat{done: make(chan struct{})}
	b.handleTelegramPrompt(chat, &chief.TelegramMessage{SessionKey: delegationTopic, Content: original})
	call := f.next()
	say := func(c subagentRequest, text string) { c.answer <- map[string]any{"content": text} }
	bash := func(c subagentRequest, cmd string) {
		t.Helper()
		args, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		c.tool("bash", string(args))
	}
	type worker struct {
		AgentID, WorkspaceID, Cwd string
		request                   subagentRequest
	}
	launch := func(branch, brief string) worker {
		t.Helper()
		bash(call, fmt.Sprintf(`byspace run -d --json --cwd '%s' --new-workspace worktree --new-branch %s --base main --profile builder '%s'`, filepath.ToSlash(f.repo), branch, brief))
		var w worker
		call, w.request = f.next(), f.next()
		if strings.Contains(call.last(), brief) {
			call, w.request = w.request, call
		}
		if err := json.Unmarshal([]byte(call.last()), &w); err != nil || w.AgentID == "" || w.Cwd == "" || w.WorkspaceID == "" || !strings.Contains(w.request.last(), brief) {
			t.Fatalf("%s launch: %s, %s", branch, call.last(), w.request.last())
		}
		return w
	}
	a := launch("target-a", "Set target.txt to all and verify the exact line. No commits, merges or releases.")
	blocked := launch("review-b", "Wait for owner authorization before editing. No commits, merges or releases.")
	if a.AgentID == blocked.AgentID || a.WorkspaceID == blocked.WorkspaceID {
		t.Fatal("shared worker or workspace")
	}
	say(call, "Started "+a.AgentID+" and "+blocked.AgentID)
	select {
	case <-chat.done:
	case <-time.After(15 * time.Second):
		t.Fatal("launch did not return while both workers were running")
	}
	deliveries := observeChiefDelivery(t, f.srv)
	review := func(source, other worker) subagentRequest {
		t.Helper()
		c := f.next()
		if !strings.Contains(c.last(), source.AgentID) || !strings.Contains(c.last(), main.ID) || strings.Contains(c.last(), other.AgentID) {
			t.Fatalf("wrong delegation in review: %s", c.last())
		}
		return c
	}
	drained := func() {
		t.Helper()
		waitForCondition(t, 15*time.Second, func() bool { return len(inboxList(t, f.srv)) == 0 }, "Chief inbox drained")
	}
	check := func(c subagentRequest, cmd string, want ...string) subagentRequest {
		t.Helper()
		bash(c, cmd)
		result := f.next()
		for _, s := range want {
			if !strings.Contains(result.last(), s) {
				t.Fatalf("%s: missing %q in %s", cmd, s, result.last())
			}
		}
		return result
	}
	const decision = "review-b is unchanged. Do you authorize editing?"
	say(blocked.request, "Owner authorization required before editing.")
	call = review(blocked, a)
	call = check(call, "byspace logs "+blocked.AgentID, "Owner authorization required")
	say(call, decision)
	waitForCondition(t, 15*time.Second, func() bool { return len(deliveries) != 0 }, "authorization request delivered")

	writeAndCheck := func(c subagentRequest, target string) subagentRequest {
		t.Helper()
		return check(c, fmt.Sprintf(`test "$BYSPACE_AGENT_ID" = '%s' && echo %s > target.txt && grep -Fx %s target.txt && echo CHECKED-$(cat target.txt)`, a.AgentID, target, target), "CHECKED-"+target)
	}
	const question = "Which platforms should be included?"
	say(writeAndCheck(a.request, "all"), question)
	call = review(a, blocked)
	call = check(call, "byspace logs "+a.AgentID, question)
	const correction = "只改 macOS. Hold for review before changing the file."
	f.run(f.repo, f.cli, "send", a.AgentID, correction)
	answer := f.next()
	if !strings.Contains(answer.last(), correction) {
		t.Fatal(answer.last())
	}
	// The old review is still in flight. Its answer should no longer reach the user.
	say(call, question)
	say(answer, "Holding for review.")
	say(review(a, blocked), "INBOX_OK\n\nThis review has no new user-facing update.")
	drained()
	if len(deliveries) != 1 || <-deliveries != "42/7: "+decision {
		t.Fatal("repeated a resolved question or misrouted the authorization request")
	}

	const summary = "Compacted. Two project tasks await review."
	compactDelegationChat(t, f, main.ID, summary)
	f.run(f.repo, f.cli, "send", a.AgentID, "Report the last check.")
	report := f.next()
	if !strings.Contains(fmt.Sprint(report.Messages), correction) {
		t.Fatal("lost direct answer on resume")
	}
	const stale = "All platforms complete. CHECKED-all."
	say(report, stale)
	call = review(a, blocked)
	context := fmt.Sprint(call.Messages)
	if !strings.Contains(context, summary) || strings.Contains(context, original) {
		t.Fatal("expected compacted context without original request")
	}
	call = check(call, "node .agents/skills/session-history/history.mjs search target-a", original)
	call = check(call, "byspace chief inbox --json", a.AgentID, main.ID, "processing")
	call = check(call, "byspace inspect --json "+a.AgentID, a.WorkspaceID, main.ID)
	call = check(call, "byspace logs "+a.AgentID, question, correction, stale)
	if strings.Index(call.last(), question) > strings.Index(call.last(), correction) ||
		strings.Index(call.last(), correction) > strings.Index(call.last(), stale) || strings.Contains(call.last(), "Owner authorization required") {
		t.Fatal("worker evidence out of order or mixed")
	}
	diff := fmt.Sprintf(`git -C '%s' diff main -- target.txt`, filepath.ToSlash(a.Cwd))
	call = check(call, diff, "-unset", "+all")
	const fix = "Repair target.txt to macOS only and rerun the exact-line check."
	bash(call, fmt.Sprintf("byspace send --json --message-id repair180 %s '%s'", a.AgentID, fix))
	call, repair := f.next(), f.next()
	if strings.Contains(call.last(), fix) {
		call, repair = repair, call
	}
	if !strings.Contains(call.last(), a.AgentID) || !strings.Contains(call.last(), "accepted") || !strings.Contains(repair.last(), fix) || !strings.Contains(fmt.Sprint(repair.Messages), correction) {
		t.Fatalf("wrong repair: %s / %s", call.last(), repair.last())
	}
	say(call, "INBOX_OK")
	say(writeAndCheck(repair, "macOS"), "Corrected. See check output.")
	call = review(a, blocked)
	call = check(call, "byspace wait --json --message-id repair180 "+a.AgentID, "completed", "Corrected. See check output.")
	call = check(call, "byspace logs --json "+a.AgentID, correction, fix, "grep -Fx macOS", "CHECKED-macOS")
	call = check(call, diff, "-unset", "+macOS")
	result := "target-a (" + a.AgentID + ") changed only target.txt to macOS. Exact-line check passed. Runtime behavior remains untested. No merge or release."
	say(call, result)
	drained()
	// Replay an identical send after delivery, then check the next inbox sweep.
	f.run(f.repo, f.cli, "send", "--message-id", "repair180", a.AgentID, fix)
	if logs := f.run(f.repo, f.cli, "logs", a.AgentID); strings.Count(logs, fix) != 1 {
		t.Fatalf("expected a single repair: %s", logs)
	}
	if err := b.heartbeat.Trigger(); err != nil {
		t.Fatal(err)
	}
	if items := inboxList(t, f.srv); len(items) != 0 {
		t.Fatalf("already handled work returned to inbox: %v", items)
	}
	if len(deliveries) != 1 || <-deliveries != "42/7: "+result {
		t.Fatal("expected only the verified result in the original chat")
	}
	checkTimeline := func(stage string) {
		t.Helper()
		sink := &recordingSink{}
		f.srv.handleFetchAgentTimeline(t.Context(), sink, request(t, map[string]any{"requestId": stage, "agentId": main.ID, "limit": 200}))
		entries, _ := responsePayload(t, sink)["entries"].([]any)
		var reports int
		for _, entry := range entries {
			item := entryItem(t, entry)
			text, _ := item["text"].(string)
			if item["type"] == "user_message" && strings.Contains(text, "Delegation inbox.") {
				t.Errorf("%s: review presented as user input", stage)
			}
			if item["type"] == "assistant_message" {
				if text == question || text == "INBOX_OK" {
					t.Errorf("%s: unpublished draft %q", stage, text)
				}
				reports += strings.Count(text, result)
			}
		}
		if reports != 1 {
			t.Fatalf("%s: got %d verified reports", stage, reports)
		}
	}
	checkTimeline("live")
	b.sweepIdleSessions(time.Now().Add(24 * time.Hour))
	if b.loadedAgent(main.ID) != nil {
		t.Fatal("Chief still loaded after delivery")
	}
	checkTimeline("reopened")
	lookup := &archiveChat{done: make(chan struct{})}
	b.handleTelegramPrompt(lookup, &chief.TelegramMessage{SessionKey: delegationTopic, Content: "What was the exact verified result?"})
	recalled := check(f.next(), "node .agents/skills/session-history/history.mjs search 'Exact-line check passed'", result, `"role":"assistant"`)
	if strings.Contains(recalled.last(), "Delegation inbox.") || strings.Contains(recalled.last(), "INBOX_OK") {
		t.Fatal("recovered private review traffic alongside the verified report")
	}
	say(recalled, "Found the verified report.")
	select {
	case <-lookup.done:
	case <-time.After(15 * time.Second):
		t.Fatal("follow-up did not settle")
	}
	git := func(dir string, args ...string) string { t.Helper(); return f.run(dir, "git", args...) }
	if git(a.Cwd, "status", "--porcelain") != "M target.txt" || git(blocked.Cwd, "status", "--porcelain") != "" || git(f.repo, "status", "--porcelain") != "" {
		t.Fatal("out-of-scope change")
	}
	base := git(f.repo, "rev-parse", "other^")
	for branch, dir := range map[string]string{"target-a": a.Cwd, "review-b": blocked.Cwd} {
		if git(dir, "branch", "--show-current") != branch || git(dir, "rev-parse", "HEAD") != base || git(dir, "rev-parse", "main") != base {
			t.Fatalf("unexpected branch, commit or merge for %s", branch)
		}
	}
}

func compactDelegationChat(t *testing.T, f chiefDelegationFixture, id, summary string) {
	t.Helper()
	b := f.srv.chief
	b.mu.Lock()
	b.archiveRunner = func(string) (string, error) { return "[ephemeral] Two tasks.", nil }
	b.mu.Unlock()
	done := make(chan string, 1)
	go func() {
		p := &fakeChiefCommandPlatform{}
		b.handleTelegramCommand(p, &chief.TelegramMessage{SessionKey: delegationTopic}, "/compact")
		done <- p.lastReply()
	}()
	f.next().answer <- map[string]any{"content": summary}
	select {
	case status := <-done:
		if strings.Contains(status, "⚠") {
			t.Fatal(status)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("compact timed out")
	}
	if b.loadedAgent(id) == nil {
		t.Fatal("Chief disappeared before sweep")
	}
	b.sweepIdleSessions(time.Now().Add(24 * time.Hour))
	if b.loadedAgent(id) != nil {
		t.Fatal("Chief still loaded after idle sweep")
	}
}
