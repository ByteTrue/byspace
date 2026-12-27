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

func TestDelegationGuideCoversProviderLookupAndLocalDelivery(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	srv.AutoUpdateInstalledSkills()
	guide, err := os.ReadFile(filepath.Join(userHome, ".agents/skills/byspace/references/delegation.md"))
	if err != nil {
		t.Fatal(err)
	}
	normalized := strings.Join(strings.Fields(string(guide)), " ")
	for _, want := range []string{
		"byspace provider ls byspace provider models PROVIDER",
		"verify the server responds before presenting its URL as ready",
		"If it is not running, say so explicitly and give the exact start command",
	} {
		if !strings.Contains(normalized, want) {
			t.Errorf("delegation guide does not contain instruction %q", want)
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
		".agents/skills/byspace/SKILL.md":                  "my project instructions: [delegate](references/delegation.md)",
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
	ref := filepath.Join(userHome, ".agents/skills/byspace/references/delegation.md")
	original, err := os.ReadFile(ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(ref); err != nil {
		t.Fatal(err)
	}
	srv.AutoUpdateInstalledSkills()
	srv.AutoUpdateInstalledSkills()
	if got, err := os.ReadFile(ref); err != nil || string(got) != string(original) {
		t.Errorf("missing target of custom entry: %v", err)
	}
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

func TestSkillSiblingRepairsPreserveCustomFiles(t *testing.T) {
	userHome := sandboxUserHome(t)
	srv := newIsolatedTestServer(t, t.TempDir())
	selection := map[string]any{"mode": "custom", "skills": []any{"byspace-project-setup", "byspace-advisor"}}
	if _, err := srv.Store().SaveDaemonConfigChecked(map[string]any{"skillsSelection": selection}); err != nil {
		t.Fatal(err)
	}
	srv.AutoUpdateInstalledSkills()
	ctx, ws := dialNamedConnection(t, srv, "skills")
	root := filepath.Join(userHome, ".agents/skills")
	edits := map[string]string{
		"byspace-advisor/SKILL.md":                         "my advisor",
		"byspace-advisor/notes.md":                         "advisor notes",
		"byspace-project-setup/references/byspace-json.md": "my config",
		"byspace-project-setup/references/local.md":        "setup notes",
	}
	missing := filepath.Join(root, "byspace-project-setup/references/project-readiness.md")
	for _, action := range []string{"startup", "save_selection", "reconcile"} {
		for rel, body := range edits {
			if err := os.WriteFile(filepath.Join(root, rel), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Remove(missing); err != nil {
			t.Fatal(err)
		}
		if action == "startup" {
			srv.AutoUpdateInstalledSkills()
		} else {
			sendSessionFrame(t, ctx, ws, map[string]any{
				"type": "agent.skills." + action + ".request", "requestId": action, "selection": selection,
			})
			resp := readUntilSessionType(t, ctx, ws, "agent.skills."+action+".response", "")
			if resp["error"] != nil || resp["confirmationRequired"] != nil {
				t.Fatalf("%s: %v", action, resp)
			}
		}
		if got, err := os.ReadFile(missing); err != nil || len(got) == 0 {
			t.Fatalf("%s did not repair missing guide: %v", action, err)
		}
		for rel, body := range edits {
			if got, err := os.ReadFile(filepath.Join(root, rel)); err != nil || string(got) != body {
				t.Errorf("%s lost %s: %v", action, rel, err)
			}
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
	if err := os.CopyFS(filepath.Join(bundle, "byspace"), os.DirFS("../skills/byspace")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(bundle, "byspace-chief"), 0o755); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.skills.save_selection.request", "requestId": "install",
		"selection": map[string]any{"mode": "custom", "skills": []string{"byspace", "byspace-chief"}},
		"targets":   []string{"agents", "claude"},
	})
	resp := readUntilSessionType(t, ctx, ws, "rpc_error", "")
	if resp["code"] != "skills_save_failed" || resp["requestId"] != "install" {
		t.Fatalf("save error: %v", resp)
	}
	if _, err := os.Stat(filepath.Join(userHome, ".claude/skills/byspace")); !os.IsNotExist(err) {
		t.Errorf("failed install left a phantom skill: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "SKILL.md")); err != nil || string(got) != string(old) {
		t.Errorf("failed install changed the existing skill: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "references/delegation.md")); !os.IsNotExist(err) {
		t.Errorf("failed install left a new reference: %v", err)
	}
}

func TestSkillSelectionRejectsBlockedReferenceDirectory(t *testing.T) {
	userHome := sandboxUserHome(t)
	source := bundledSkillsForTest(t)
	dir := filepath.Join(userHome, ".agents", "skills", "byspace-project-setup")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(dir, "references")
	if err := os.WriteFile(blocker, []byte("keep my notes"), 0600); err != nil {
		t.Fatal(err)
	}
	status := skillsStatus{Ops: []skillOp{{Kind: "install", Name: "byspace", Targets: []string{"agents"}}, {Kind: "install", Name: "byspace-project-setup", Targets: []string{"agents"}}}}
	err := applySkillsStatus(source, userHome, status)
	if err == nil || !strings.Contains(err.Error(), "references") {
		t.Fatalf("expected reference conflict, got %v", err)
	}
	if data, err := os.ReadFile(blocker); err != nil || string(data) != "keep my notes" {
		t.Fatalf("lost existing file: %q %v", data, err)
	}
	for _, p := range []string{filepath.Join(dir, "SKILL.md"), filepath.Join(filepath.Dir(dir), "byspace")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("unexpected partial installation: %s (%v)", p, err)
		}
	}
}

func TestSkillReconcileReportsBlockedInstallPaths(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	ctx, ws := dialNamedConnection(t, srv, "skills")
	dir := filepath.Join(userHome, ".agents/skills/byspace")
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	check := func(id, path, want string) {
		t.Helper()
		sendSessionFrame(t, ctx, ws, map[string]any{"type": "agent.skills.reconcile.request", "requestId": id})
		resp := readUntilSessionType(t, ctx, ws, "agent.skills.reconcile.response", "")
		msg, _ := resp["error"].(string)
		if !strings.Contains(msg, path) || !strings.Contains(msg, want) {
			t.Errorf("reconcile should identify %s and require a %s, got %q", path, want, msg)
		}
	}
	check("blocked-dir", dir, "directory")
	if got, err := os.ReadFile(dir); err != nil || string(got) != "keep" {
		t.Fatalf("lost conflicting file: %v", err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(dir, "SKILL.md")
	if err := os.MkdirAll(entry, 0o755); err != nil {
		t.Fatal(err)
	}
	check("blocked-entry", entry, "regular file")
	if info, err := os.Stat(entry); err != nil || !info.IsDir() {
		t.Fatalf("lost conflicting directory: %v", err)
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
		want, err := os.ReadFile(filepath.Join("..", "skills", rel))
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

func TestSkillReconcileReportsUnusableCustomDelegationLink(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	srv.AutoUpdateInstalledSkills()
	dir := filepath.Join(userHome, ".agents/skills/byspace")
	entry := filepath.Join(dir, "SKILL.md")
	for _, target := range []string{"references/delegation.md", "./references/delegation.md", "references/delegation.md#review", "./references/delegation.md#review"} {
		t.Run(target, func(t *testing.T) {
			checkCustomDelegationLink(t, entry, dir, target, srv)
		})
	}
}

func checkCustomDelegationLink(t *testing.T, entry, dir, target string, srv *Server) {
	t.Helper()
	ctx, ws := dialNamedConnection(t, srv, "skills")
	custom := "Follow [our policy](" + target + ") before dispatch."
	if err := os.WriteFile(entry, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	ref := filepath.Join(dir, "references/delegation.md")
	guide, err := os.ReadFile(ref)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(ref); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ref, guide, 0o644); err != nil {
			t.Fatal(err)
		}
	})
	heading, _, _ := strings.Cut(string(guide), "\n")
	for _, kind := range []string{"empty", "truncated", "directory"} {
		var want string
		if kind == "truncated" {
			want = heading
		}
		if kind == "directory" {
			if err := os.Remove(ref); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(ref, 0o755); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(ref, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		sendSessionFrame(t, ctx, ws, map[string]any{"type": "agent.skills.reconcile.request", "requestId": kind})
		resp := readUntilSessionType(t, ctx, ws, "agent.skills.reconcile.response", "")
		msg, _ := resp["error"].(string)
		if !strings.Contains(msg, ref) || !strings.Contains(msg, "retry") {
			t.Errorf("%s: expected a repair action for %s, got %q", kind, ref, msg)
		}
		if got, err := os.ReadFile(entry); err != nil || string(got) != custom {
			t.Fatalf("%s: changed the custom entry: %v", kind, err)
		}
		if kind == "directory" {
			if info, err := os.Stat(ref); err != nil || !info.IsDir() {
				t.Fatalf("lost conflicting directory: %v", err)
			}
		} else if got, err := os.ReadFile(ref); err != nil || string(got) != want {
			t.Fatalf("%s: changed conflicting guide: %v", kind, err)
		}
	}
}

func TestSkillRepairIsolatesBlockedCustomLinkExceptOnSave(t *testing.T) {
	for _, action := range []string{"startup", "reconcile", "save_selection"} {
		t.Run(action, func(t *testing.T) {
			userHome, srv := selectedBySpaceSkills(t)
			srv.AutoUpdateInstalledSkills()
			stock := filepath.Join(userHome, ".agents/skills/byspace")
			custom := filepath.Join(userHome, ".claude/skills/byspace")
			if action == "reconcile" {
				// Exercise both a failure after a repair and a failure before it.
				stock, custom = custom, stock
			}
			const ref = "references/delegation.md"
			const instructions = "Follow [my policy](references/delegation.md)"
			entry := filepath.Join(custom, "SKILL.md")
			blocked := filepath.Join(custom, ref)
			missing := filepath.Join(stock, ref)
			if err := os.WriteFile(entry, []byte(instructions), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(blocked, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(missing); err != nil {
				t.Fatal(err)
			}
			if action == "startup" {
				srv.AutoUpdateInstalledSkills()
			} else {
				ctx, ws := dialNamedConnection(t, srv, "skills")
				sendSessionFrame(t, ctx, ws, map[string]any{
					"type": "agent.skills." + action + ".request", "requestId": action,
					"selection": map[string]any{"mode": "custom", "skills": []string{"byspace", "byspace-chief"}},
					"targets":   []string{"agents", "claude"},
				})
				if action == "save_selection" {
					resp := readUntilSessionType(t, ctx, ws, "rpc_error", "")
					if resp["code"] != "skills_save_failed" {
						t.Fatalf("save error: %v", resp)
					}
				} else {
					resp := readUntilSessionType(t, ctx, ws, "agent.skills.reconcile.response", "")
					msg, _ := resp["error"].(string)
					if !strings.Contains(msg, blocked) || !strings.Contains(msg, "retry") {
						t.Errorf("expected repair action for %s, got %q", blocked, msg)
					}
				}
			}
			if got, err := os.ReadFile(entry); err != nil || string(got) != instructions {
				t.Errorf("custom entry changed: %v", err)
			}
			if got, err := os.ReadFile(blocked); err != nil || len(got) != 0 {
				t.Errorf("blocked guide changed: %v", err)
			}
			if got, err := os.ReadFile(missing); action == "save_selection" {
				if !os.IsNotExist(err) {
					t.Errorf("failed save did not roll back the other home: %v", err)
				}
			} else if err != nil || len(got) == 0 {
				t.Errorf("stock link left dangling: %v", err)
			}
		})
	}
}

func TestSkillSaveRejectsUnusableEntryOrGuide(t *testing.T) {
	for _, file := range []string{"SKILL.md", "references/delegation.md"} {
		t.Run(file, func(t *testing.T) {
			userHome, srv := selectedBySpaceSkills(t)
			srv.AutoUpdateInstalledSkills()
			blocked := filepath.Join(userHome, ".claude/skills/byspace", file)
			missing := filepath.Join(userHome, ".agents/skills/byspace/references/delegation.md")
			if err := os.WriteFile(blocked, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(missing); err != nil {
				t.Fatal(err)
			}
			selection, targets := savedSkillsState(srv.Store().LoadDaemonConfig())
			source, sourceErr := srv.resolveSkillsSourceDir()
			if sourceErr != nil {
				t.Fatal(sourceErr)
			}
			status := getSkillsStatus(source, userHome, selection, targets)
			err := applySkillsStatus(source, userHome, status)
			if err == nil || !strings.Contains(err.Error(), blocked) || !strings.Contains(err.Error(), "retry") {
				t.Errorf("expected actionable save failure at %s, got %v", blocked, err)
			}
			if _, err := os.Stat(missing); !os.IsNotExist(err) {
				t.Errorf("save did not roll back: %v", err)
			}
			if err := repairSkills(source, userHome, status); err == nil || !strings.Contains(err.Error(), blocked) {
				t.Errorf("automatic repair did not report %s: %v", blocked, err)
			}
			if got, err := os.ReadFile(blocked); err != nil || len(got) != 0 {
				t.Errorf("overwrote empty user file: %v", err)
			}
			if got, err := os.ReadFile(missing); err != nil || len(got) == 0 {
				t.Errorf("automatic repair failed in unaffected home: %v", err)
			}
		})
	}
}

func TestSkillProtectedCustomizationDoesNotPromptForUpdate(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	srv.AutoUpdateInstalledSkills()
	for _, file := range []string{".agents/skills/byspace/SKILL.md", ".claude/skills/byspace/references/delegation.md"} {
		if err := os.WriteFile(filepath.Join(userHome, file), []byte("Ask the team to review every change.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, ws := dialNamedConnection(t, srv, "skills")
	for _, action := range []string{"get_status", "reconcile", "get_status"} {
		sendSessionFrame(t, ctx, ws, map[string]any{"type": "agent.skills." + action + ".request", "requestId": action})
		resp := readUntilSessionType(t, ctx, ws, "agent.skills."+action+".response", "")
		if resp["state"] != "up-to-date" {
			t.Fatalf("protected customization still prompts for updates: %v", resp["ops"])
		}
	}
}

func TestSkillRepairChecksCustomDependenciesAndOldMetadata(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	srv.AutoUpdateInstalledSkills()
	base := filepath.Join(userHome, ".agents/skills")
	source, sourceErr := srv.resolveSkillsSourceDir()
	if sourceErr != nil {
		t.Fatal(sourceErr)
	}
	dir := filepath.Join(base, "byspace")
	entry := filepath.Join(dir, "SKILL.md")
	guide := filepath.Join(dir, "references/delegation.md")
	old, err := os.ReadFile("testdata/byspace-861bf53d.md")
	if err != nil {
		t.Fatal(err)
	}
	header, _, ok := strings.Cut(string(skillMarkdownLF(old)), "\n---\n")
	if !ok {
		t.Fatal("missing old frontmatter")
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(entry, header+"\n---\n")
	sel, targets := savedSkillsState(srv.Store().LoadDaemonConfig())
	if err := repairSkills(source, userHome, getSkillsStatus(source, userHome, sel, targets)); err == nil || !strings.Contains(err.Error(), entry) {
		t.Errorf("metadata-only entry accepted: %v", err)
	}
	write(entry, "Follow `references/delegation.md` before dispatch.")
	if err := os.Remove(guide); err != nil {
		t.Fatal(err)
	}
	srv.AutoUpdateInstalledSkills()
	if got, err := os.ReadFile(guide); err != nil || len(got) == 0 {
		t.Errorf("code-span guide not repaired: %v", err)
	}
	write(guide, "\ufeff <!-- no instructions -->\n")
	if err := repairSkills(source, userHome, getSkillsStatus(source, userHome, sel, targets)); err == nil || !strings.Contains(err.Error(), guide) {
		t.Errorf("empty guide accepted: %v", err)
	}
	const name = "byspace-project-setup"
	setup := filepath.Join(base, name)
	if err := os.MkdirAll(setup, 0o755); err != nil {
		t.Fatal(err)
	}
	custom := "Read [team requirements](references/project-readiness.md) first."
	write(filepath.Join(setup, "SKILL.md"), custom)
	sel = map[string]any{"mode": "custom", "skills": []any{name}}
	if err := repairSkills(source, userHome, getSkillsStatus(source, userHome, sel, targets)); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(setup, "references/project-readiness.md")); err != nil || len(got) == 0 {
		t.Errorf("missing setup dependency: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(setup, "SKILL.md")); err != nil || string(got) != custom {
		t.Errorf("replaced custom setup entry: %v", err)
	}
}

func TestSkillRepairOnlyFollowsActualBundledTargets(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	srv.AutoUpdateInstalledSkills()
	base := filepath.Join(userHome, ".agents/skills")
	dir := filepath.Join(base, "byspace")
	ref := filepath.Join(dir, "references/delegation.md")
	write := func(file, body string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "SKILL.md"), "Follow [`references/delegation.md`](team.md).\n<!-- Read `references/delegation.md` -->")
	write(filepath.Join(dir, "team.md"), "Ask the team first.")
	if err := os.Remove(ref); err != nil {
		t.Fatal(err)
	}
	srv.AutoUpdateInstalledSkills()
	if _, err := os.Stat(ref); !os.IsNotExist(err) {
		t.Errorf("installed an unrelated reference: %v", err)
	}
	setup := filepath.Join(base, "byspace-project-setup")
	if err := os.MkdirAll(setup, 0o755); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(setup, "SKILL.md")
	refs := filepath.Join(setup, "references")
	write(entry, "Ask our team for project setup.")
	write(refs, "personal notes")
	selection := map[string]any{"mode": "custom", "skills": []any{"byspace", "byspace-project-setup", "byspace-chief"}}
	source := bundledSkillsForTest(t)
	status := func() skillsStatus { return getSkillsStatus(source, userHome, selection, SkillTargetIDs) }
	if err := applySkillsStatus(source, userHome, status()); err != nil {
		t.Errorf("unrelated custom path blocked save: %v", err)
	}
	if err := os.Remove(refs); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(refs, 0o755); err != nil {
		t.Fatal(err)
	}
	write(entry, "Follow [the checklist](references/project-readiness.md).")
	target := filepath.Join(refs, "project-readiness.md")
	for _, body := range []string{"# Review\n", "<!-- placeholder -->", "\ufeff \n"} {
		write(target, body)
		if err := repairSkills(source, userHome, status()); err == nil || !strings.Contains(err.Error(), target) {
			t.Errorf("unusable reference accepted: %q: %v", body, err)
		}
		if got, err := os.ReadFile(target); err != nil || string(got) != body {
			t.Fatal("overwrote custom content")
		}
	}
}

// Exercise the installed checkout comparison after a Worker commit and a base ref move.
func TestInstalledDelegationReviewsCommittedChanges(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	srv.AutoUpdateInstalledSkills()
	guide, err := os.ReadFile(filepath.Join(userHome, ".agents/skills/byspace/references/delegation.md"))
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	gitInit(t, repo)
	writeRepoFile(t, repo, "target.txt", "initial\n")
	gitIn(t, repo, "add", "target.txt")
	gitIn(t, repo, "commit", "-qm", "initial")
	gitIn(t, repo, "branch", "source-base")
	start := gitOut(t, repo, "rev-parse", "source-base")
	gitIn(t, repo, "checkout", "-qb", "worker")
	writeRepoFile(t, repo, "target.txt", "implemented\n")
	gitIn(t, repo, "commit", "-qam", "implementation")
	writeRepoFile(t, repo, "second.txt", "follow-up\n")
	gitIn(t, repo, "add", "second.txt")
	gitIn(t, repo, "commit", "-qm", "second change")
	gitIn(t, repo, "branch", "-f", "source-base", "HEAD")
	if gitOut(t, repo, "status", "--porcelain") != "" || gitOut(t, repo, "diff", "source-base", "--") != "" {
		t.Fatal("expected a clean checkout and advanced base")
	}
	var diff string
	for line := range strings.SplitSeq(string(guide), "\n") {
		args := strings.Fields(line)
		if len(args) < 5 || args[0] != "git" || args[1] != "-C" || args[3] != "diff" {
			continue
		}
		for i, arg := range args {
			switch arg {
			case "START_SHA":
				args[i] = start
			case "BASE":
				args[i] = "source-base"
			}
		}
		diff = gitOut(t, repo, args[3:]...)
	}
	if !strings.Contains(diff, "+implemented") || !strings.Contains(diff, "-initial") || !strings.Contains(diff, "+follow-up") {
		t.Fatalf("installed procedure missed the committed change: %s", diff)
	}
}

func assertSkillRefreshesOnlyPristine(t *testing.T, fixture, rel, customSuffix string) {
	t.Helper()
	userHome, srv := selectedBySpaceSkills(t)
	srv.AutoUpdateInstalledSkills()
	ref := filepath.Join(userHome, rel)
	current, err := os.ReadFile(ref)
	if err != nil {
		t.Fatal(err)
	}
	previous, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	if string(previous) == string(current) {
		t.Fatal("fixture should be older than the bundled guide")
	}
	old := strings.ReplaceAll(strings.ReplaceAll(string(previous), "\r\n", "\n"), "\n", "\r\n")
	if err := os.WriteFile(ref, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	srv.AutoUpdateInstalledSkills()
	got, err := os.ReadFile(ref)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(current) {
		t.Errorf("did not refresh known guide: got %q, want %q", got, current)
	}
	custom := old + customSuffix
	if err := os.WriteFile(ref, []byte(custom), 0o600); err != nil {
		t.Fatal(err)
	}
	srv.AutoUpdateInstalledSkills()
	got, err = os.ReadFile(ref)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != custom {
		t.Errorf("overwrote customization: got %q, want %q", got, custom)
	}
}

func TestSkillRefreshesOnlyKnownDelegationGuide(t *testing.T) {
	for _, fixture := range []string{"delegation-19fbb387.md", "delegation-90ed5513.md"} {
		t.Run(fixture, func(t *testing.T) {
			assertSkillRefreshesOnlyPristine(t, fixture, ".agents/skills/byspace/references/delegation.md", "\nAsk our team first.\n")
		})
	}
}

func TestManagedSkillsDocumentRuntimeGuidance(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	srv.AutoUpdateInstalledSkills()
	for _, tc := range []struct {
		rel   string
		wants []string
	}{
		{".agents/skills/byspace/SKILL.md", []string{
			"byspace provider ls", "byspace provider models",
			"BySpace source code or local catalog/config files",
			"byspace worktree archive", "git worktree remove",
			"report its error", "unless the user asks for that diagnosis",
		}},
		{".agents/skills/byspace-chief/SKILL.md", []string{
			"byspace provider ls", "byspace provider models",
			"BySpace source code or local catalog/config files",
			"byspace worktree archive", "git worktree remove",
			"report its error", "unless the user asks for that diagnosis",
			"⏰ Scheduled reminder",
			"Do not create another cron job for the same task unless the user asks to reschedule",
			"byspace chief cron edit",
		}},
	} {
		data, err := os.ReadFile(filepath.Join(userHome, tc.rel))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range tc.wants {
			if !strings.Contains(string(data), want) {
				t.Errorf("%s does not document %q", tc.rel, want)
			}
		}
	}
}

func TestSkillRefreshesOnlyPristineV0370Skills(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fixture string
		rel     string
	}{
		{"byspace", "byspace-66743a62.md", ".agents/skills/byspace/SKILL.md"},
		{"byspace-chief", "byspace-chief-d13cf825.md", ".agents/skills/byspace-chief/SKILL.md"},
		{"byspace-chief-66743a62", "byspace-chief-66743a62.md", ".agents/skills/byspace-chief/SKILL.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertSkillRefreshesOnlyPristine(t, tc.fixture, tc.rel, "\nOur team customization.\n")
		})
	}
}

func TestSkillRefreshesOnlyPristineChiefSkill(t *testing.T) {
	assertSkillRefreshesOnlyPristine(t, "byspace-chief-90ed5513.md", ".agents/skills/byspace-chief/SKILL.md", "\nOur team uses Chief differently.\n")
}

func TestSkillPartialEntryAndUnwritableGuide(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	srv.AutoUpdateInstalledSkills()
	dir := filepath.Join(userHome, ".agents/skills/byspace")
	entry := filepath.Join(dir, "SKILL.md")
	guide := filepath.Join(dir, "references/delegation.md")
	raw, err := os.ReadFile(entry)
	if err != nil {
		t.Fatal(err)
	}
	prefix, _, ok := strings.Cut(string(skillMarkdownLF(raw)), "\n---\n")
	if !ok {
		t.Fatal("expected skill frontmatter")
	}
	prefix += "\n---\n"
	if err := os.WriteFile(entry, []byte(prefix), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(guide); err != nil {
		t.Fatal(err)
	}
	selection, targets := savedSkillsState(srv.Store().LoadDaemonConfig())
	source, sourceErr := srv.resolveSkillsSourceDir()
	if sourceErr != nil {
		t.Fatal(sourceErr)
	}
	status := getSkillsStatus(source, userHome, selection, targets)
	if err := repairSkills(source, userHome, status); err == nil || !strings.Contains(err.Error(), entry) {
		t.Errorf("truncated entry was accepted: %v", err)
	}
	if got, err := os.ReadFile(entry); err != nil || string(got) != prefix {
		t.Fatalf("changed partial entry: %v", err)
	}
	if err := os.WriteFile(entry, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	// Only the reference directory denies writes. Simulate that failure even on privileged test hosts.
	write := func(path string, data, previous []byte, mode os.FileMode) error {
		if path == guide {
			return &os.PathError{Op: "write", Path: path, Err: os.ErrPermission}
		}
		return os.WriteFile(path, data, mode)
	}
	var diagnostic error
	err = repairBySpaceSkill(source, filepath.Dir(dir), "byspace", write, func(e error) { diagnostic = e })
	if err != nil || diagnostic == nil || !strings.Contains(diagnostic.Error(), guide) {
		t.Errorf("missing creation diagnostic: %v %v", err, diagnostic)
	}
	if got, err := os.ReadFile(entry); err != nil || strings.Contains(string(got), "references/delegation.md") {
		t.Errorf("unwritable guide still advertised: %v", err)
	}
	srv.AutoUpdateInstalledSkills()
	if got, err := os.ReadFile(entry); err != nil || string(got) != string(raw) {
		t.Errorf("failed to restore stock link: %v", err)
	}
}

func TestSkillRepairReconnectsRestoredCustomGuide(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	srv.AutoUpdateInstalledSkills()
	dir := filepath.Join(userHome, ".agents/skills/byspace")
	const ref = "references/delegation.md"
	path := filepath.Join(dir, ref)
	const custom = "Ask our review team before dispatch."
	for _, body := range []string{custom, "", custom} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		srv.AutoUpdateInstalledSkills()
		entry, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
		if err != nil || strings.Contains(string(entry), ref) != (body != "") {
			t.Fatalf("wrong link state for guide %q: %v", body, err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != body {
			t.Fatalf("changed guide: %v", err)
		}
	}
}

func TestSkillStartupWithdrawsLinkToTruncatedGuide(t *testing.T) {
	userHome, srv := selectedBySpaceSkills(t)
	srv.AutoUpdateInstalledSkills()
	const ref = "references/delegation.md"
	dir := filepath.Join(userHome, ".agents/skills/byspace")
	guide, err := os.ReadFile(filepath.Join(dir, ref))
	if err != nil {
		t.Fatal(err)
	}
	heading, _, _ := strings.Cut(string(guide), "\n")
	if err := os.WriteFile(filepath.Join(dir, ref), []byte(heading), 0o644); err != nil {
		t.Fatal(err)
	}
	srv.AutoUpdateInstalledSkills()
	entry, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil || strings.Contains(string(entry), ref) || !strings.Contains(string(entry), "unavailable") {
		t.Errorf("stock entry still advertises truncated guide: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, ref)); err != nil || string(got) != heading {
		t.Errorf("truncated guide was overwritten: %v", err)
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
	for _, id := range []string{"withdraw", "still-blocked"} {
		sendSessionFrame(t, ctx, ws, map[string]any{"type": "agent.skills.reconcile.request", "requestId": id})
		resp := readUntilSessionType(t, ctx, ws, "agent.skills.reconcile.response", "")
		msg, _ := resp["error"].(string)
		for _, dir := range []string{agents, claude} {
			path := filepath.Join(dir, ref)
			if !strings.Contains(msg, path) || !strings.Contains(msg, "retry") {
				t.Errorf("%s: expected repair action for %s, got %q", id, path, msg)
			}
			entry, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
			if err != nil || strings.Contains(string(entry), ref) || !strings.Contains(string(entry), "unavailable") {
				t.Errorf("%s: skill should explain that delegation is unavailable: %v", dir, err)
			}
			info, err := os.Stat(path)
			if err != nil || info.IsDir() != (dir == claude) || (dir == agents && info.Size() != 0) {
				t.Fatalf("%s: conflicting reference replaced: %v", dir, err)
			}
		}
		srv.AutoUpdateInstalledSkills()
	}
	for _, dir := range []string{agents, claude} {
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
