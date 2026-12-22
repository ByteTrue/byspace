package server

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/store"
)

const capabilityLaunchFixtureEnv = "BYSPACE_CAPABILITY_LAUNCH_FIXTURE"

// TestProviderLaunchCapabilityFixtureProcess is both the child process used by
// TestBareLauncherIdentityMatchesActualSpawn and a no-op test in normal runs.
func TestProviderLaunchCapabilityFixtureProcess(t *testing.T) {
	if os.Getenv(capabilityLaunchFixtureEnv) != "1" {
		return
	}
	executable, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	entry, err := json.Marshal(map[string]any{
		"executable": executable,
		"args":       os.Args[1:],
	})
	if err != nil {
		os.Exit(3)
	}
	log, err := os.OpenFile(os.Getenv("BYSPACE_CAPABILITY_LAUNCH_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(4)
	}
	if _, err := log.Write(append(entry, '\n')); err != nil {
		_ = log.Close()
		os.Exit(5)
	}
	_ = log.Close()
	for _, arg := range os.Args[1:] {
		if arg == "--version" {
			os.Exit(0)
		}
	}
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var request map[string]any
		if err := decoder.Decode(&request); err != nil {
			if err == io.EOF {
				os.Exit(0)
			}
			os.Exit(6)
		}
		result := map[string]any{}
		switch request["method"] {
		case "initialize":
			result["agentCapabilities"] = map[string]any{"loadSession": true}
		case "session/new":
			result["sessionId"] = "capability-launch-session"
		}
		if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": result}); err != nil {
			os.Exit(7)
		}
	}
}

func copyCapabilityLaunchExecutable(t *testing.T, dir, filename string) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, filename)
	if err := os.WriteFile(path, data, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBareLauncherIdentityMatchesActualSpawn(t *testing.T) {
	home := t.TempDir()
	selected := t.TempDir()
	selectedAlternative := t.TempDir()
	ambient := t.TempDir()
	filename := "capability-launch-fixture"
	if runtime.GOOS == "windows" {
		filename += ".exe"
	}
	selectedPath := copyCapabilityLaunchExecutable(t, selected, filename)
	_ = copyCapabilityLaunchExecutable(t, selectedAlternative, filename)
	ambientPath := copyCapabilityLaunchExecutable(t, ambient, filename)
	logPath := filepath.Join(home, "launch.jsonl")

	t.Setenv("PATH", ambient)
	t.Setenv("PATHEXT", ".EXE")
	providerID := "launch-fixture"
	providerConfig := func(pathDir string) map[string]any {
		return map[string]any{
			"extends": "acp",
			"command": []any{filename[:len(filename)-len(filepath.Ext(filename))], "-test.run=^TestProviderLaunchCapabilityFixtureProcess$"},
			"env": map[string]any{
				"PATH":                          pathDir,
				"PATHEXT":                       ".EXE",
				capabilityLaunchFixtureEnv:      "1",
				"BYSPACE_CAPABILITY_LAUNCH_LOG": logPath,
			},
		}
	}
	srv := newAgentCreateTestServerAt(t, home)
	saveConfig := func(pathDir string) {
		t.Helper()
		if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
			providerID: providerConfig(pathDir),
		}}); err != nil {
			t.Fatal(err)
		}
	}
	saveConfig(selected)
	rec := store.AgentRecord{ID: "launch-identity", Provider: providerID, Cwd: t.TempDir(), LastStatus: "idle"}

	// Explicit empty and unset environments must not inherit the ambient sentinel.
	unset := providers.ProviderEnvironment([]string{"PATH=" + ambient}, map[string]any{"unsetEnv": []any{"PATH"}})
	if got := execres.LookupEnv(filename[:len(filename)-len(filepath.Ext(filename))], unset); got != "" {
		t.Fatalf("unset PATH resolved ambient sentinel %q", got)
	}
	if got := execres.LookupEnv(filename[:len(filename)-len(filepath.Ext(filename))], []string{}); got != "" {
		t.Fatalf("explicit empty environment resolved ambient sentinel %q", got)
	}
	if got := execres.LookupEnv(filename[:len(filename)-len(filepath.Ext(filename))], nil); got != ambientPath {
		t.Fatalf("nil environment resolved %q, want ambient %q", got, ambientPath)
	}

	first := srv.agentCapabilities(rec, nil)
	if first.AdapterKey == "" {
		t.Fatal("cold capability identity is empty")
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("cold capability read launched or probed the provider: %v", err)
	}
	// Replacing the shadowed ambient sentinel must not change the selected identity.
	if err := os.WriteFile(ambientPath, []byte("unselected ambient sentinel replacement"), 0o700); err != nil {
		t.Fatal(err)
	}
	if same := srv.agentCapabilities(rec, nil).AdapterKey; same != first.AdapterKey {
		t.Fatal("ambient launcher replacement changed the effective capability identity")
	}

	saveConfig(selectedAlternative)
	alternative := srv.agentCapabilities(rec, nil)
	if alternative.AdapterKey == first.AdapterKey {
		t.Fatal("changing effective Config.Env PATH did not change the capability identity")
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("cold capability read after config change launched or probed the provider: %v", err)
	}
	// A stored observation for the previous effective env must not be reused.
	rec.CapabilitySnapshot = &first
	if rebound := srv.agentCapabilities(rec, nil); rebound.AdapterKey != alternative.AdapterKey {
		t.Fatalf("stale capability observation survived effective PATH change: %q", rebound.AdapterKey)
	}

	// Launch through the server's highest seam and prove the spawned executable is
	// the effective-PATH fixture A, not the ambient sentinel B, without a version probe.
	saveConfig(selected)
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp, err := srv.startOrGetPiAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if mp.recordSnapshot().CapabilitySnapshot == nil || mp.recordSnapshot().CapabilitySnapshot.AdapterKey != first.AdapterKey {
		t.Fatalf("launch snapshot key = %+v, want %q", mp.recordSnapshot().CapabilitySnapshot, first.AdapterKey)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("launch count = %d, want one actual spawn without version probe: %s", len(lines), raw)
	}
	var launched struct {
		Executable string   `json:"executable"`
		Args       []string `json:"args"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &launched); err != nil {
		t.Fatal(err)
	}
	samePath := func(a, b string) bool {
		if runtime.GOOS == "windows" {
			return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
		}
		return filepath.Clean(a) == filepath.Clean(b)
	}
	if !samePath(launched.Executable, selectedPath) {
		t.Fatalf("spawned executable = %q, want selected fixture %q (ambient sentinel %q)", launched.Executable, selectedPath, ambientPath)
	}
	for _, arg := range launched.Args {
		if arg == "--version" {
			t.Fatalf("actual launch included a version probe: %v", launched.Args)
		}
	}
}
