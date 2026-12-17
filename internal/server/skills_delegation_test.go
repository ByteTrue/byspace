package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstalledBySpaceDelegationWithoutChief(t *testing.T) {
	userHome := sandboxUserHome(t)
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.Store().SaveDaemonConfigChecked(map[string]any{
		"skillsSelection": map[string]any{"mode": "custom", "skills": []any{"byspace"}},
	}); err != nil {
		t.Fatal(err)
	}
	srv.AutoUpdateInstalledSkills()

	const reference = "references/delegation.md"
	for _, target := range []string{".agents", ".claude"} {
		dir := filepath.Join(userHome, target, "skills", "byspace")
		for _, file := range []string{"SKILL.md", reference} {
			path := filepath.Join(dir, file)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if file == "SKILL.md" && !strings.Contains(string(data), reference) {
				t.Errorf("%s does not point to %s", path, reference)
			}
			for _, dependency := range []string{"chief", "soul.md", "user.md", "memory.md", "heartbeat.md"} {
				if strings.Contains(strings.ToLower(string(data)), dependency) {
					t.Errorf("%s references %q", path, dependency)
				}
			}
		}
	}
}

func selectedBySpaceSkills(t *testing.T) (string, *Server) {
	t.Helper()
	userHome := sandboxUserHome(t)
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.Store().SaveDaemonConfigChecked(map[string]any{
		"skillsSelection": map[string]any{"mode": "custom", "skills": []any{"byspace", "byspace-chief"}},
	}); err != nil {
		t.Fatal(err)
	}
	return userHome, srv
}

func TestSkillUpgradePreservesCustomFiles(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	srv.AutoUpdateInstalledSkills()

	edits := map[string]string{
		".agents/skills/byspace/SKILL.md":                  "my project instructions",
		".agents/skills/byspace/references/local/notes.md": "private notes",
		".claude/skills/byspace/references/delegation.md":  "my delegation policy",
		".claude/skills/byspace-chief/SKILL.md":            "my assistant instructions",
		".claude/skills/byspace-chief/local/notes.md":      "assistant notes",
	}
	for rel, body := range edits {
		path := filepath.Join(userHome, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	srv.AutoUpdateInstalledSkills()
	srv.AutoUpdateInstalledSkills()
	for rel, want := range edits {
		if got, err := os.ReadFile(filepath.Join(userHome, rel)); err != nil || string(got) != want {
			t.Errorf("startup lost %s: %v", rel, err)
		}
	}
}

func TestSkillSelectionAddsProjectSetupWithoutReplacingCustomSkills(t *testing.T) {
	userHome := sandboxUserHome(t)
	srv := newIsolatedTestServer(t, t.TempDir())
	ctx, ws := dialNamedConnection(t, srv, "skills")
	save := func(id string, names ...string) {
		t.Helper()
		sendSessionFrame(t, ctx, ws, map[string]any{
			"type": "agent.skills.save_selection.request", "requestId": id,
			"selection": map[string]any{"mode": "custom", "skills": names},
			"targets":   []string{"agents", "claude"},
		})
		resp := readUntilSessionType(t, ctx, ws, "agent.skills.save_selection.response", "")
		if resp["confirmationRequired"] != nil || resp["selectionSaved"] != true {
			t.Fatalf("save %s: %v", id, resp)
		}
	}
	save("install", "byspace", "byspace-chief")
	edits := map[string]string{
		".agents/skills/byspace/SKILL.md":                 "my workflow",
		".agents/skills/byspace/references/personal.md":   "private notes",
		".claude/skills/byspace/references/delegation.md": "my delegation policy",
		".claude/skills/byspace-chief/SKILL.md":           "my assistant instructions",
		".claude/skills/byspace-chief/personal.md":        "assistant notes",
	}
	for rel, body := range edits {
		if err := os.WriteFile(filepath.Join(userHome, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	save("add", "byspace", "byspace-chief", "byspace-project-setup")
	if entry, err := os.ReadFile(filepath.Join(userHome, ".claude/skills/byspace/SKILL.md")); err != nil || !strings.Contains(string(entry), "references/delegation.md") {
		t.Errorf("save disconnected the existing custom policy: %v", err)
	}
	for _, target := range []string{".agents", ".claude"} {
		if data, err := os.ReadFile(filepath.Join(userHome, target, "skills/byspace-project-setup/SKILL.md")); err != nil || len(data) == 0 {
			t.Errorf("project setup missing in %s: %v", target, err)
		}
	}
	for rel, want := range edits {
		if got, err := os.ReadFile(filepath.Join(userHome, rel)); err != nil || string(got) != want {
			t.Errorf("save lost %s: %v", rel, err)
		}
	}
}

func TestSkillReconcileKeepsUnselectedCopyUntilConfirmedRemoval(t *testing.T) {
	userHome := sandboxUserHome(t)
	srv := newIsolatedTestServer(t, t.TempDir())
	ctx, ws := dialNamedConnection(t, srv, "skills")
	dir := filepath.Join(userHome, ".agents/skills/byspace")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(entry, []byte("my instructions"), 0o644); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "agent.skills.reconcile.request", "requestId": "repair"})
	readUntilSessionType(t, ctx, ws, "agent.skills.reconcile.response", "")
	request := map[string]any{
		"type": "agent.skills.save_selection.request", "requestId": "remove",
		"selection": map[string]any{"mode": "custom", "skills": []string{}},
		"targets":   []string{"agents"},
	}
	sendSessionFrame(t, ctx, ws, request)
	resp := readUntilSessionType(t, ctx, ws, "agent.skills.save_selection.response", "")
	if data, err := os.ReadFile(entry); err != nil || string(data) != "my instructions" || resp["confirmationRequired"] == nil {
		t.Fatalf("unconfirmed removal: %v, %v", err, resp)
	}
	request["requestId"] = "confirm"
	request["confirmedRemovals"] = []string{"byspace"}
	sendSessionFrame(t, ctx, ws, request)
	readUntilSessionType(t, ctx, ws, "agent.skills.save_selection.response", "")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("confirmed removal left %s: %v", dir, err)
	}
}

func TestSkillSelectionRollsBackUpgradeIfAnotherSkillFails(t *testing.T) {
	userHome := sandboxUserHome(t)
	srv := newIsolatedTestServer(t, t.TempDir())
	ctx, ws := dialNamedConnection(t, srv, "skills")
	old, err := os.ReadFile("testdata/byspace-861bf53d.md")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(userHome, ".agents/skills/byspace")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), old, 0o644); err != nil {
		t.Fatal(err)
	}
	// The second bundled skill is incomplete, after the first upgrade succeeds.
	bundle := t.TempDir()
	t.Setenv("BYSPACE_SKILLS_DIR", bundle)
	if err := os.CopyFS(filepath.Join(bundle, "byspace"), os.DirFS("skills/byspace")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(bundle, "byspace-chief"), 0o755); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.skills.save_selection.request", "requestId": "install",
		"selection": map[string]any{"mode": "custom", "skills": []string{"byspace", "byspace-chief"}},
		"targets":   []string{"agents"},
	})
	readUntilSessionType(t, ctx, ws, "rpc_error", "")
	if got, err := os.ReadFile(filepath.Join(dir, "SKILL.md")); err != nil || string(got) != string(old) {
		t.Errorf("failed install changed the existing skill: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "references/delegation.md")); !os.IsNotExist(err) {
		t.Errorf("failed install left a new reference: %v", err)
	}
}

func TestSkillUpgradeFrom861bf53d(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	root := filepath.Join(userHome, ".agents", "skills")
	for _, name := range []string{"byspace", "byspace-chief"} {
		old, err := os.ReadFile(filepath.Join("testdata", name+"-861bf53d.md"))
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Join(dir, "references", "personal"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), old, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "references", "personal", "note"), []byte("mine"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	srv.AutoUpdateInstalledSkills()
	srv.AutoUpdateInstalledSkills()
	for _, rel := range []string{"byspace/SKILL.md", "byspace/references/delegation.md", "byspace-chief/SKILL.md"} {
		want, err := os.ReadFile(filepath.Join("skills", rel))
		if err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{".agents", ".claude"} {
			if got, err := os.ReadFile(filepath.Join(userHome, target, "skills", rel)); err != nil || string(got) != string(want) {
				t.Errorf("%s did not receive %s: %v", target, rel, err)
			}
		}
	}
	for _, name := range []string{"byspace", "byspace-chief"} {
		if got, err := os.ReadFile(filepath.Join(root, name, "references", "personal", "note")); err != nil || string(got) != "mine" {
			t.Errorf("upgrade lost %s personal note: %v", name, err)
		}
	}
}

func TestSkillReconcileWithdrawsBrokenStockLinkUntilReferenceIsRepaired(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	srv.AutoUpdateInstalledSkills()
	ctx, ws := dialNamedConnection(t, srv, "skills")
	const ref = "references/delegation.md"
	agents := filepath.Join(userHome, ".agents/skills/byspace")
	claude := filepath.Join(userHome, ".claude/skills/byspace")
	if err := os.WriteFile(filepath.Join(agents, ref), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(claude, ref)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(claude, ref), 0o755); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "agent.skills.reconcile.request", "requestId": "repair"})
	readUntilSessionType(t, ctx, ws, "agent.skills.reconcile.response", "")
	srv.AutoUpdateInstalledSkills()
	for _, dir := range []string{agents, claude} {
		entry, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
		if err != nil || strings.Contains(string(entry), ref) || !strings.Contains(string(entry), "unavailable") {
			t.Errorf("%s: skill should explain that delegation is unavailable: %v", dir, err)
		}
		info, err := os.Stat(filepath.Join(dir, ref))
		if err != nil || info.IsDir() != (dir == claude) || (dir == agents && info.Size() != 0) {
			t.Fatalf("%s: conflicting reference replaced: %v", dir, err)
		}
		if err := os.Remove(filepath.Join(dir, ref)); err != nil {
			t.Fatal(err)
		}
	}
	srv.AutoUpdateInstalledSkills()
	for _, dir := range []string{agents, claude} {
		if data, err := os.ReadFile(filepath.Join(dir, ref)); err != nil || len(data) == 0 {
			t.Errorf("%s: reference not restored: %v", dir, err)
		}
		if entry, err := os.ReadFile(filepath.Join(dir, "SKILL.md")); err != nil || !strings.Contains(string(entry), ref) {
			t.Errorf("%s: link not restored: %v", dir, err)
		}
	}
}

func TestSkillUpgradeRequiresUsableDelegationReference(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	// One target already has the current link (from a Windows checkout) but
	// lost its reference. The other has an older skill and a path collision.
	srv.AutoUpdateInstalledSkills()
	agents := filepath.Join(userHome, ".agents", "skills", "byspace")
	claude := filepath.Join(userHome, ".claude", "skills", "byspace")
	current, err := os.ReadFile(filepath.Join(agents, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	crlf := strings.ReplaceAll(strings.ReplaceAll(string(current), "\r\n", "\n"), "\n", "\r\n")
	if err := os.WriteFile(filepath.Join(agents, "SKILL.md"), []byte(crlf), 0o644); err != nil {
		t.Fatal(err)
	}
	const ref = "references/delegation.md"
	if err := os.Remove(filepath.Join(agents, ref)); err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile("testdata/byspace-861bf53d.md")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claude, "SKILL.md"), old, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claude, ref), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv.AutoUpdateInstalledSkills()
	if got, err := os.ReadFile(filepath.Join(agents, ref)); err != nil || len(got) == 0 {
		t.Errorf("missing delegation reference: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(claude, "SKILL.md")); err != nil || string(got) != string(old) {
		t.Errorf("replaced the standalone skill despite a reference conflict: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(claude, ref)); err != nil || string(got) != "mine" {
		t.Errorf("lost the user's delegation reference: %v", err)
	}
}
