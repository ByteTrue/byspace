package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readChiefFile(t *testing.T, root, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func openChiefWorkspace(t *testing.T, home string) {
	t.Helper()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
}

const (
	chiefUserPrefix = "# Local rules\r\nKeep examples short.\r\n"
	chiefUserSuffix = "\r\n\r\nPreserve local notes.\r\n"
)

func customizeChiefWorkspace(t *testing.T, ws string) map[string]string {
	t.Helper()
	files := map[string]string{
		".agents/skills/offline/SKILL.md": "---\nname: offline\ndescription: Missing tool.\nmetadata: {\"nanobot\":{\"requires\":{\"bins\":[\"chief-missing-713\"]}}}\n---\nUNAVAILABLE-91\n",
		"USER.md":                         "Prefer SI units.\n",
		"memory/MEMORY.md":                "Project: Atlas.\n",
		"memory/wiki/index.md":            "Reference only: fern.\n",
		".agents/skills/weather/SKILL.md": "---\nname: weather\ndescription: Local forecast.\n---\nReply exactly: MIST-731.\n",
	}
	for name, content := range files {
		writeRepoFile(t, ws, name, content)
	}
	writeRepoFile(t, ws, "AGENTS.md", chiefUserPrefix+readChiefContextRegion(t, ws)+chiefContextEnd+chiefUserSuffix)
	return files
}

func TestChiefReopenKeepsCustomizations(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(home, "chief")
	openChiefWorkspace(t, home)
	for name, initial := range map[string]string{
		"SOUL.md":                         "Solve by doing",
		"USER.md":                         "# User Profile",
		"memory/MEMORY.md":                "# Long-term Memory",
		"memory/wiki/index.md":            "# Knowledge Wiki Index",
		"HEARTBEAT.md":                    "## Active Tasks",
		".agents/skills/weather/SKILL.md": "Get current weather and forecasts.",
	} {
		if !strings.Contains(readChiefFile(t, ws, name), initial) {
			t.Fatalf("new %s lacks %q", name, initial)
		}
	}
	files := customizeChiefWorkspace(t, ws)
	for reopen := 1; reopen <= 2; reopen++ {
		openChiefWorkspace(t, home)
		for name, want := range files {
			if got := readChiefFile(t, ws, name); got != want {
				t.Fatalf("reopen %d changed %s: %q", reopen, name, got)
			}
		}
		agents := readChiefFile(t, ws, "AGENTS.md")
		prefix, rest, _ := strings.Cut(agents, chiefContextStart)
		region, suffix, _ := strings.Cut(rest, chiefContextEnd)
		if prefix != chiefUserPrefix || suffix != chiefUserSuffix {
			t.Fatalf("reopen %d changed text around the context region: %q and %q", reopen, prefix, suffix)
		}
		for _, want := range []string{"Prefer SI units.", "Project: Atlas.", "Local forecast."} {
			if strings.Count(region, want) != 1 {
				t.Fatalf("reopen %d: expected %q once in AGENTS.md", reopen, want)
			}
		}
	}
}
