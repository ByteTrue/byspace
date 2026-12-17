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
