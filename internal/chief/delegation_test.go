package chief

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const legacySkillPath = ".agents/skills/delegate-development/SKILL.md"

func newDelegationWorkspace(t *testing.T) string {
	t.Helper()
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(ws, legacySkillPath)), 0o755); err != nil {
		t.Fatal(err)
	}
	return ws
}

func TestChiefRefreshesKnownDelegationGuide(t *testing.T) {
	for _, fixture := range []string{"delegation-19fbb387.md", "delegation-90ed5513.md"} {
		t.Run(fixture, func(t *testing.T) {
			ws := newDelegationWorkspace(t)
			const ref = "references/delegation.md"
			if _, err := EnsureWorkspace(ws); err != nil {
				t.Fatal(err)
			}
			original := readWorkspaceFile(t, ws, ref)
			old := readWorkspaceFile(t, "../server/testdata", fixture)
			if old == original {
				t.Fatal("fixture should be older than the bundled guide")
			}
			old = strings.ReplaceAll(strings.ReplaceAll(old, "\r\n", "\n"), "\n", "\r\n")
			writeWorkspaceFile(t, ws, ref, old)
			if _, err := EnsureWorkspace(ws); err != nil {
				t.Fatal(err)
			}
			if readWorkspaceFile(t, ws, ref) != original || !strings.Contains(readContextRegion(t, ws), ref) {
				t.Error("prior stock guide lost the delegation route")
			}
			custom := old + "\nAsk my team first.\n"
			writeWorkspaceFile(t, ws, ref, custom)
			if _, err := EnsureWorkspace(ws); err != nil {
				t.Fatal(err)
			}
			if readWorkspaceFile(t, ws, ref) != custom {
				t.Fatal("overwrote customized delegation guide")
			}
		})
	}
}

func TestChiefDelegationSkipsUnusableLegacy(t *testing.T) {
	ws := newDelegationWorkspace(t)
	for _, body := range []string{
		"\ufeff---\r\nname: delegate-development\r\n---\r\n# Delegation\r\n\r\n## Dispatch\r\n",
		"# Delegation\r\nRead `.\\missing.md` first.\r\n",
		"<!-- TODO: write instructions -->\r\n# Dispatch\r\n",
		"Follow [the checklist](missing.md\r\n",
		"Team procedure: read `missing.md` first.\r\n",
		"请阅读 `missing.md`。\n",
		"Check `missing.md` before dispatch.\n",
		"Follow [Review](#missing).\n",
		"Check the project instructions in `./AGENTS.md`.\r\n",
	} {
		writeWorkspaceFile(t, ws, legacySkillPath, body)
		if _, err := EnsureWorkspace(ws); err != nil {
			t.Fatal(err)
		}
		region := readContextRegion(t, ws)
		if strings.Count(region, "references/delegation.md") != 1 || strings.Contains(region, legacySkillPath) {
			t.Errorf("unusable skill displaced working shared guidance: %q", body)
		}
		if readWorkspaceFile(t, ws, legacySkillPath) != body {
			t.Fatal("replaced a customized skill")
		}
	}
}

func TestChiefDelegationSkipsBlankDependency(t *testing.T) {
	ws := newDelegationWorkspace(t)
	writeWorkspaceFile(t, ws, legacySkillPath, "Follow [our checklist](team.md).\n")
	writeWorkspaceFile(t, ws, ".agents/skills/delegate-development/team.md", "\ufeff \n<!-- placeholder -->\n# Review\t")
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if region := readContextRegion(t, ws); !strings.Contains(region, "references/delegation.md") || strings.Contains(region, legacySkillPath) {
		t.Fatal("blank guide displaced working guidance")
	}
}

func TestChiefDelegationRechecksLocalLink(t *testing.T) {
	for _, body := range []string{
		"# Delegation\r\nFollow [our checklist](./team.md).\r\n",
		"Team delegation procedure:\r\nFollow [the checklist](team.md)\r\n",
		"Follow [the brief](brief.md) and [the checklist](team.md).\r\n",
		"Read `brief.md` and `team.md`.\r\n",
		"Read `brief.md`, or `team.md`.\r\n",
		"Follow [the brief](brief.md) and `team.md`.\r\n",
	} {
		ws := newDelegationWorkspace(t)
		writeWorkspaceFile(t, ws, ".agents/skills/delegate-development/brief.md", "Verify the project branch.\n")
		writeWorkspaceFile(t, ws, legacySkillPath, body)
		if _, err := EnsureWorkspace(ws); err != nil {
			t.Fatal(err)
		}
		if region := readContextRegion(t, ws); !strings.Contains(region, "references/delegation.md") || strings.Contains(region, legacySkillPath) {
			t.Errorf("dangling link displaced the shared guidance: %q", body)
		}
		writeWorkspaceFile(t, ws, ".agents/skills/delegate-development/team.md", "Ask the review team first.\r\n")
		if _, err := SyncWorkspaceContext(ws); err != nil {
			t.Fatal(err)
		}
		if region := readContextRegion(t, ws); !strings.Contains(region, legacySkillPath) || strings.Contains(region, "references/delegation.md") {
			t.Fatal("repaired team checklist did not regain priority")
		}
		if readWorkspaceFile(t, ws, legacySkillPath) != body {
			t.Fatal("changed the user's link")
		}
	}
}

func TestChiefDelegationPrefersValidCustomInstructions(t *testing.T) {
	ws := newDelegationWorkspace(t)
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	writeWorkspaceFile(t, ws, ".agents/skills/delegate-development/team.md", "Ask the team first.\n")
	for _, body := range []string{
		"Ask the team before assigning a reviewer.\r\n",
		"Follow [Review](#review).\r\n\r\n## Review\r\nAsk a second Worker to check the diff.\r\n",
		"Ask the Worker to respect the project's `AGENTS.md` before editing.\r\n",
		"Ask the Worker to read `AGENTS.md` in the project before editing.\r\n",
		"Read `AGENTS.md#Build` before editing.\r\n",
		"The Worker should update `README.md` when changing the CLI.\r\n",
		"Ask the Worker to read `README.md` in the project.\r\n",
		"Ask the Worker to read `docs/testing.md` in the project.\r\n",
		"Follow [our checklist](./team.md \"Review first\").\r\n",
		"Follow [`checklist.md`](team.md).\r\n",
	} {
		writeWorkspaceFile(t, ws, legacySkillPath, body)
		if _, err := SyncWorkspaceContext(ws); err != nil {
			t.Fatal(err)
		}
		if region := readContextRegion(t, ws); !strings.Contains(region, legacySkillPath) || strings.Contains(region, "references/delegation.md") {
			t.Errorf("valid custom instructions lost priority: %q", body)
		}
		if readWorkspaceFile(t, ws, legacySkillPath) != body {
			t.Fatal("changed the user's instructions")
		}
	}
}

func TestChiefDelegationDefersRetirementUntilReferenceIsComplete(t *testing.T) {
	ws := newDelegationWorkspace(t)
	const legacy = legacySkillPath
	const ref = "references/delegation.md"
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	stock := strings.ReplaceAll(readWorkspaceFile(t, "testdata", "delegate-development-861bf53d.md"), "\r\n", "\n")
	original := strings.ReplaceAll(stock, "\n", "\r\n")
	shared := strings.ReplaceAll(readWorkspaceFile(t, ws, ref), "\r\n", "\n")
	partial := shared[:16]
	writeWorkspaceFile(t, ws, legacy, original)
	writeWorkspaceFile(t, ws, ref, partial)
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if readWorkspaceFile(t, ws, legacy) != original || readWorkspaceFile(t, ws, ref) != partial {
		t.Fatal("retired the old skill or overwrote an incomplete reference")
	}
	if region := readContextRegion(t, ws); !strings.Contains(region, legacy) || strings.Contains(region, ref) {
		t.Fatal("lost working guidance during interrupted upgrade")
	}
	writeWorkspaceFile(t, ws, ref, strings.ReplaceAll(shared, "\n", "\r\n"))
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if region := readContextRegion(t, ws); !strings.Contains(region, ref) || strings.Contains(region, legacy) || strings.Contains(readWorkspaceFile(t, ws, legacy), "byspace run") {
		t.Fatal("did not finish upgrade after restoring the full reference")
	}
}
