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

func TestChiefDelegationSkipsUnusableLegacy(t *testing.T) {
	ws := newDelegationWorkspace(t)
	for _, body := range []string{
		"\ufeff---\r\nname: delegate-development\r\n---\r\n# Delegation\r\n\r\n## Dispatch\r\n",
		"# Delegation\r\nRead `.\\missing.md` first.\r\n",
		"<!-- TODO: write instructions -->\r\n# Dispatch\r\n",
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

func TestChiefDelegationRechecksLocalLink(t *testing.T) {
	ws := newDelegationWorkspace(t)
	const legacy = legacySkillPath
	const body = "# Delegation\r\nFollow [our checklist](./team.md).\r\n"
	writeWorkspaceFile(t, ws, legacy, body)
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if region := readContextRegion(t, ws); !strings.Contains(region, "references/delegation.md") || strings.Contains(region, legacy) {
		t.Fatal("dangling link displaced the shared guidance")
	}
	writeWorkspaceFile(t, ws, ".agents/skills/delegate-development/team.md", "Ask the review team first.\r\n")
	if _, err := SyncWorkspaceContext(ws); err != nil {
		t.Fatal(err)
	}
	if region := readContextRegion(t, ws); !strings.Contains(region, legacy) || strings.Contains(region, "references/delegation.md") {
		t.Fatal("repaired team checklist did not regain priority")
	}
	if readWorkspaceFile(t, ws, legacy) != body {
		t.Fatal("changed the user's link")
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
