package chief

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestContextRegionIsTheGeneratedRegionOfAgentsMd(t *testing.T) {
	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}

	region, err := ContextRegion(workspaceDir)
	if err != nil {
		t.Fatalf("ContextRegion failed: %v", err)
	}

	if !strings.Contains(region, "## Runtime") {
		t.Fatalf("region does not carry the generated context:\n%s", region)
	}
	if strings.Contains(region, contextStartMarker) || strings.Contains(region, contextEndMarker) {
		t.Fatalf("region carries its own markers:\n%s", region)
	}
}

func TestContextRegionIgnoresTextOutsideTheRegion(t *testing.T) {
	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}
	before, err := ContextRegion(workspaceDir)
	if err != nil {
		t.Fatalf("ContextRegion failed: %v", err)
	}

	agentsPath := filepath.Join(workspaceDir, "AGENTS.md")
	agents, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentsPath, append(agents, []byte("\n## My own notes\n\nKeep the build green.\n")...), 0o644); err != nil {
		t.Fatal(err)
	}

	after, err := ContextRegion(workspaceDir)
	if err != nil {
		t.Fatalf("ContextRegion failed: %v", err)
	}
	if after != before {
		t.Fatalf("region changed although only text outside it did:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestContextRegionChangesWhenAMemorySyncRewritesIt(t *testing.T) {
	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}
	before, err := ContextRegion(workspaceDir)
	if err != nil {
		t.Fatalf("ContextRegion failed: %v", err)
	}

	memory := "# Long-term Memory\n\nThe user ships releases on Fridays.\n"
	if err := os.WriteFile(filepath.Join(workspaceDir, "memory", "MEMORY.md"), []byte(memory), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SyncWorkspaceContext(workspaceDir); err != nil {
		t.Fatalf("SyncWorkspaceContext failed: %v", err)
	}

	after, err := ContextRegion(workspaceDir)
	if err != nil {
		t.Fatalf("ContextRegion failed: %v", err)
	}
	if after == before {
		t.Fatal("region is the same after a memory sync rewrote it")
	}
	if !strings.Contains(after, "The user ships releases on Fridays.") {
		t.Fatalf("region does not carry the new memory:\n%s", after)
	}
}

// The workspace layout belongs to the identity, so the summary of what the agent can do closes
// the region and nothing follows it.
func TestContextRegionEndsWithTheSkillsSummary(t *testing.T) {
	workspaceDir := t.TempDir()
	if _, err := EnsureWorkspace(workspaceDir); err != nil {
		t.Fatalf("EnsureWorkspace failed: %v", err)
	}
	region, err := ContextRegion(workspaceDir)
	if err != nil {
		t.Fatalf("ContextRegion failed: %v", err)
	}

	layout := strings.Index(region, "memory/history.jsonl")
	skills := strings.LastIndex(region, "# Skills")
	if layout < 0 {
		t.Fatalf("the region does not describe the workspace layout:\n%s", region)
	}
	if skills < 0 {
		t.Fatalf("the region does not carry the skills summary:\n%s", region)
	}
	if layout > skills {
		t.Fatalf("the workspace layout comes after the skills summary:\n%s", region)
	}
	if tail := strings.TrimSpace(region[skills:]); strings.Contains(tail, "\n# ") {
		t.Fatalf("a section follows the skills summary:\n%s", tail)
	}
	if strings.Contains(region, "# Chief Workspace") {
		t.Fatalf("the region still carries a separate workspace section:\n%s", region)
	}
}

func TestContextRegionReportsAMissingAgentsFile(t *testing.T) {
	if _, err := ContextRegion(t.TempDir()); err == nil {
		t.Fatal("ContextRegion reported no error for a workspace without AGENTS.md")
	}
}

func TestContextRegionOfAgentsMdWithoutMarkersIsEmpty(t *testing.T) {
	workspaceDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspaceDir, "AGENTS.md"), []byte("# Handwritten\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	region, err := ContextRegion(workspaceDir)
	if err != nil {
		t.Fatalf("ContextRegion failed: %v", err)
	}
	if region != "" {
		t.Fatalf("region = %q, want empty for a file without markers", region)
	}
}
