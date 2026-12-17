package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestListClaudeSessionsExcludesSubagentSidecarsAndSidechainEntries(t *testing.T) {
	tmp := t.TempDir()
	claudeDir := filepath.Join(tmp, ".claude")
	workDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	projectDir := ClaudeProjectDir(workDir, claudeDir)
	subagentsDir := filepath.Join(projectDir, "11111111-1111-4111-8111-111111111111", "subagents")
	workflowsDir := filepath.Join(subagentsDir, "workflows", "wf_1")
	for _, dir := range []string{projectDir, subagentsDir, workflowsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	cwdJSON, err := json.Marshal(workDir)
	if err != nil {
		t.Fatal(err)
	}
	writeLines := func(path string, lines ...string) {
		t.Helper()
		content := ""
		for _, line := range lines {
			content += line + "\n"
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Main session transcript: must appear.
	writeLines(filepath.Join(projectDir, "11111111-1111-4111-8111-111111111111.jsonl"),
		`{"type":"user","isSidechain":false,"sessionId":"11111111-1111-4111-8111-111111111111","cwd":`+string(cwdJSON)+`,"timestamp":"2026-12-17T01:00:00Z","message":{"role":"user","content":"Main Claude prompt"}}`,
		`{"type":"assistant","isSidechain":false,"sessionId":"11111111-1111-4111-8111-111111111111","cwd":`+string(cwdJSON)+`,"timestamp":"2026-12-17T01:00:05Z","message":{"role":"assistant","content":[{"type":"text","text":"Main Claude reply"}]}}`,
	)

	// 2. Nested subagent sidecar under <sessionId>/subagents/: must be excluded.
	writeLines(filepath.Join(subagentsDir, "agent-a8374cfab26a4702b.jsonl"),
		`{"parentUuid":null,"isSidechain":true,"agentId":"a8374cfab26a4702b","type":"user","sessionId":"11111111-1111-4111-8111-111111111111","cwd":`+string(cwdJSON)+`,"timestamp":"2026-12-17T01:01:00Z","message":{"role":"user","content":"Subagent sidecar prompt"}}`,
	)

	// 3. Nested workflow subagent under <sessionId>/subagents/workflows/: must be excluded.
	writeLines(filepath.Join(workflowsDir, "agent-wf1.jsonl"),
		`{"parentUuid":null,"isSidechain":true,"agentId":"wf1","type":"user","sessionId":"11111111-1111-4111-8111-111111111111","cwd":`+string(cwdJSON)+`,"timestamp":"2026-12-17T01:02:00Z","message":{"role":"user","content":"Workflow subagent prompt"}}`,
	)

	// 4. Top-level transcript containing only sidechain rows: must be excluded.
	writeLines(filepath.Join(projectDir, "22222222-2222-4222-8222-222222222222.jsonl"),
		`{"type":"user","isSidechain":true,"sessionId":"22222222-2222-4222-8222-222222222222","cwd":`+string(cwdJSON)+`,"timestamp":"2026-12-17T01:03:00Z","message":{"role":"user","content":"Sidechain only"}}`,
	)

	// 5. Top-level transcript with an earlier sidechain row and a real main row: must keep main title only.
	writeLines(filepath.Join(projectDir, "33333333-3333-4333-8333-333333333333.jsonl"),
		`{"type":"user","isSidechain":true,"sessionId":"33333333-3333-4333-8333-333333333333","cwd":`+string(cwdJSON)+`,"timestamp":"2026-12-17T01:04:00Z","message":{"role":"user","content":"Sidechain leaked title"}}`,
		`{"type":"user","isSidechain":false,"sessionId":"33333333-3333-4333-8333-333333333333","cwd":`+string(cwdJSON)+`,"timestamp":"2026-12-17T01:04:01Z","message":{"role":"user","content":"Real main title"}}`,
	)

	for _, cwd := range []string{"", workDir} {
		sessions, err := ListClaudeSessions(claudeDir, cwd, 50)
		if err != nil {
			t.Fatalf("cwd=%q err=%v", cwd, err)
		}
		if len(sessions) != 2 {
			t.Fatalf("cwd=%q got %d sessions, want 2: %+v", cwd, len(sessions), sessions)
		}
		titlesByHandle := map[string]string{}
		for _, s := range sessions {
			titlesByHandle[s.ProviderHandleID] = s.Title
		}
		if titlesByHandle["11111111-1111-4111-8111-111111111111"] != "Main Claude prompt" {
			t.Fatalf("cwd=%q unexpected main title: %+v", cwd, titlesByHandle)
		}
		if titlesByHandle["33333333-3333-4333-8333-333333333333"] != "Real main title" {
			t.Fatalf("cwd=%q sidechain leaked into title: %+v", cwd, titlesByHandle)
		}
	}
}
