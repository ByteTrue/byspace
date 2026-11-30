package agenthooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// installInto prepares a provider whose config lives in a temp dir.
func installInto(t *testing.T, providerID string, existing string) (Provider, string) {
	t.Helper()
	dir := t.TempDir()
	provider, ok := Find(providerID)
	if !ok {
		t.Fatalf("unknown provider %q", providerID)
	}
	originalFile := provider.ConfigFile
	path := filepath.Join(dir, filepath.FromSlash(originalFile))
	if existing != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(existing), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Point ConfigPath at the temp dir: ConfigDir becomes the temp dir itself and ConfigFile the
	// basename, so ConfigPath joins them into the path we prepared.
	provider.ConfigDir = dir
	provider.ConfigDirEnv = ""
	provider.ConfigFile = originalFile
	return provider, path
}

// A user may have their own hooks in the same file. Overwriting the file silently deletes their
// work, so install merges and uninstall filters by marker.
func TestInstallPreservesUserHooks(t *testing.T) {
	existing := `{
  "hooks": {
    "Stop": [
      {"matcher": "", "hooks": [{"type": "command", "command": "echo user-hook"}]}
    ]
  },
  "otherSetting": true
}`
	provider, path := installInto(t, "claude", existing)

	if err := Install(provider); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "user-hook") {
		t.Fatal("the user's hook was deleted")
	}
	if !strings.Contains(text, "otherSetting") {
		t.Fatal("an unrelated setting was deleted")
	}
	if !strings.Contains(text, "hooks claude Stop") {
		t.Fatalf("our hook is missing: %s", text)
	}

	// Uninstall removes only ours.
	if err := Uninstall(provider); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	after := string(raw)
	if !strings.Contains(after, "user-hook") {
		t.Fatal("uninstall removed the user's hook")
	}
	if strings.Contains(after, "hooks claude") {
		t.Fatalf("our hook survived uninstall: %s", after)
	}
}

// Installing twice must not produce two entries: the hook would report twice per event.
func TestInstallIsIdempotent(t *testing.T) {
	provider, path := installInto(t, "codex", "")
	for i := 0; i < 3; i++ {
		if err := Install(provider); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	hooks := config["hooks"].(map[string]any)
	entries := hooks["Stop"].([]any)
	if len(entries) != 1 {
		t.Fatalf("%d entries for Stop after three installs", len(entries))
	}

	// A daemon start reconciles enabled providers. If the file already matches, install must not
	// reformat it: mtime proves nothing was written.
	past := time.Unix(1000, 0)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	if err := Install(provider); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatal("install rewrote a config it had already written")
	}
}

// A malformed settings file is reported rather than replaced: silently overwriting it would
// destroy whatever the user was editing.
func TestInstallRefusesMalformedConfig(t *testing.T) {
	provider, path := installInto(t, "claude", "{not json")
	if err := Install(provider); err == nil {
		t.Fatal("a malformed config must be reported")
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != "{not json" {
		t.Fatal("the malformed file was overwritten")
	}
}

// Removing every hook must not leave an empty array behind: it reads as a configured but broken
// list.
func TestUninstallRemovesEmptyEventLists(t *testing.T) {
	provider, path := installInto(t, "claude", "")
	if err := Install(provider); err != nil {
		t.Fatal(err)
	}
	if err := Uninstall(provider); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	var config map[string]any
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	if _, present := config["hooks"]; present {
		t.Fatalf("hooks key survived with nothing in it: %s", raw)
	}
}

// Uninstall runs at every daemon start; a config with no BySpace hooks must stay byte-for-byte.
func TestUninstallLeavesUnrelatedConfigAlone(t *testing.T) {
	existing := `{"otherSetting":true}`
	provider, path := installInto(t, "claude", existing)
	if err := Uninstall(provider); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != existing {
		t.Fatalf("file was rewritten: %s", raw)
	}
}

// Same filename can be the user's own plugin; overwriting it deletes their code.
func TestPluginFileRefusesForeignFile(t *testing.T) {
	provider, path := installInto(t, "opencode", "export default function mine() {}\n")
	if err := Install(provider); err == nil {
		t.Fatal("a foreign plugin file must not be overwritten")
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "mine") {
		t.Fatal("the user's plugin was overwritten")
	}
}

func TestPluginFileInstallAndUninstall(t *testing.T) {
	provider, path := installInto(t, "opencode", "")
	if err := Install(provider); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), openCodePluginMarker) {
		t.Fatal("the plugin lacks its owner marker")
	}
	// The queue is what keeps an older busy report from landing after idle.
	if !strings.Contains(string(raw), "pendingHook") {
		t.Fatal("the plugin does not serialise its reports")
	}
	// Both OpenCode generations load this file through different entrypoints.
	if !strings.Contains(string(raw), "session.execution.started") ||
		!strings.Contains(string(raw), "server()") || !strings.Contains(string(raw), "setup(ctx)") {
		t.Fatal("the plugin does not translate both OpenCode event contracts")
	}

	if err := Uninstall(provider); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatal("uninstall left the plugin behind")
	}
}

// An old BySpace-written plugin must be replaced with the current one. The marker is what says
// the file is ours; refusing it would leave an outdated event contract installed forever.
func TestPluginFileRefreshesStaleOwnCopy(t *testing.T) {
	provider, path := installInto(t, "opencode", openCodePluginMarker+"\nexport default {};\n")
	if err := Install(provider); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != openCodePluginSource {
		t.Fatal("the stale plugin was not refreshed")
	}
}

// Startup reconciles enabled providers; a current file must not be rewritten.
func TestPluginFileInstallIsNoOpWhenCurrent(t *testing.T) {
	provider, path := installInto(t, "opencode", openCodePluginSource)
	past := time.Unix(1000, 0)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	if err := Install(provider); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatal("install rewrote an already-current plugin")
	}
}

// A source without the marker would be written but never removed, because uninstall recognises
// only the marker.
func TestPluginFileSourceMustContainMarker(t *testing.T) {
	provider, path := installInto(t, "opencode", "")
	provider.Source = "export default {};\n"
	if err := Install(provider); err == nil {
		t.Fatal("a source without the marker must be rejected")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("a rejected source was written")
	}
}

// Pi's source is copied from the Node daemon. Tie it to the events the registry declares so a
// truncated or renamed handler cannot ship.
func TestPiExtensionHandlesDeclaredEvents(t *testing.T) {
	provider, ok := Find("pi")
	if !ok {
		t.Fatal("pi is not registered")
	}
	for _, event := range provider.Events {
		if !strings.Contains(provider.Source, "pi.on(\""+event.Name+"\"") {
			t.Fatalf("the Pi extension does not handle %s", event.Name)
		}
	}
}

// Pi is also a plugin file. The Node daemon wrote the same marker, so an extension installed
// before the Go port must be recognised and removed instead of lingering after the switch is off.
func TestPiExtensionIsInstalledAndRemoved(t *testing.T) {
	provider, path := installInto(t, "pi", "")
	if err := Install(provider); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), piExtensionMarker) {
		t.Fatalf("the extension lacks its owner marker: %s", raw)
	}

	if err := Uninstall(provider); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatal("uninstall left the extension behind")
	}
}

func TestPiExtensionFromNodeDaemonIsRemoved(t *testing.T) {
	provider, path := installInto(t, "pi", piExtensionMarker+"\nexport default function old(pi) {}\n")
	if err := Uninstall(provider); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatal("the Node-installed extension survived")
	}
}

// The switch under daemon.terminalAgentHooks decides whether the file exists. A JSON config
// decodes as map[string]any; the store default is map[string]bool.
func TestApplyChangeFollowsSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	provider, ok := Find("pi")
	if !ok {
		t.Fatal("pi is not registered")
	}
	path := filepath.Join(dir, filepath.FromSlash(provider.ConfigFile))

	off := map[string]any{"terminalAgentHooks": map[string]any{}}
	on := map[string]any{"terminalAgentHooks": map[string]any{"pi": true}}
	if results := ApplyChange(off, on); results["pi"] != nil {
		t.Fatalf("install failed: %v", results["pi"])
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("enabled pi hook was not installed: %v", err)
	}

	// A save that does not mention pi must leave the installed file alone.
	if results := ApplyChange(on, off); len(results) != 0 {
		t.Fatalf("an absent switch was applied: %v", results)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("an unrelated save removed the installed hook")
	}

	disabled := map[string]any{"terminalAgentHooks": map[string]bool{"pi": false}}
	if results := ApplyChange(on, disabled); results["pi"] != nil {
		t.Fatalf("uninstall failed: %v", results["pi"])
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("disabled pi hook survived")
	}

	// A stale file can exist with no switch in the current config. An explicit false must still
	// remove it instead of being treated as "already off".
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(piExtensionMarker+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if results := ApplyChange(off, disabled); results["pi"] != nil {
		t.Fatalf("uninstall failed: %v", results["pi"])
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("explicit false did not remove a stale hook")
	}
}

// Agent config dirs are shared by every BySpace home, so startup must leave a provider this home
// never configured alone. An explicit false still removes it.
func TestSyncLeavesUnmanagedProvidersAlone(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	provider, ok := Find("pi")
	if !ok {
		t.Fatal("pi is not registered")
	}
	path := filepath.Join(dir, filepath.FromSlash(provider.ConfigFile))

	unmanaged := map[string]any{"terminalAgentHooks": map[string]any{}}
	if results := Sync(unmanaged); len(results) != 0 {
		t.Fatalf("unmanaged providers were reconciled: %v", results)
	}
	if results := Sync(map[string]any{"terminalAgentHooks": map[string]any{"pi": true}}); results["pi"] != nil {
		t.Fatalf("install failed: %v", results["pi"])
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("enabled provider was not installed")
	}
	if results := Sync(unmanaged); len(results) != 0 {
		t.Fatalf("an absent switch was applied: %v", results)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("an absent switch removed the installed hook")
	}
	if results := Sync(map[string]any{"terminalAgentHooks": map[string]any{"pi": false}}); results["pi"] != nil {
		t.Fatalf("uninstall failed: %v", results["pi"])
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("explicitly disabled provider survived")
	}
}

// OpenCode reads its config from XDG by default and from OPENCODE_CONFIG_DIR when set. Writing
// anywhere else leaves the plugin undiscovered, and disabling cannot remove what Node installed.
func TestProviderHomeHonoursConfigOverrides(t *testing.T) {
	provider, ok := Find("opencode")
	if !ok {
		t.Fatal("opencode is not registered")
	}
	dir := t.TempDir()
	t.Setenv("OPENCODE_CONFIG_DIR", filepath.Join(dir, "override"))
	home, err := provider.ProviderHome()
	if err != nil {
		t.Fatal(err)
	}
	if home != filepath.Join(dir, "override") {
		t.Fatalf("OPENCODE_CONFIG_DIR was ignored: %s", home)
	}

	t.Setenv("OPENCODE_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "xdg"))
	home, err = provider.ProviderHome()
	if err != nil {
		t.Fatal(err)
	}
	if home != filepath.Join(dir, "xdg", "opencode") {
		t.Fatalf("XDG_CONFIG_HOME was ignored: %s", home)
	}
}

// The hook runs only inside a BySpace terminal: otherwise every agent event outside BySpace spawns
// a process that then has nothing to report.
func TestShellCommandIsGuarded(t *testing.T) {
	command := ShellCommand("claude", "Stop")
	if !strings.Contains(command, "BYSPACE_TERMINAL_ID") {
		t.Fatalf("not guarded: %s", command)
	}
	if !strings.Contains(command, "hooks claude Stop") {
		t.Fatalf("wrong event: %s", command)
	}
	if !strings.Contains(command, "BYSPACE_HOOK_CLI") {
		t.Fatalf("the CLI path is not overridable: %s", command)
	}
}

// Every provider must declare the events its config or plugin actually reports. The counts catch
// a dropped or duplicated event; TestPiExtensionHandlesDeclaredEvents ties Pi's declarations to
// its handlers.
func TestProvidersDeclareExpectedEvents(t *testing.T) {
	want := map[string]int{"claude": 5, "codex": 5, "opencode": 5, "pi": 5}
	for _, provider := range Providers {
		expected, ok := want[provider.ID]
		if !ok {
			t.Fatalf("unexpected provider %q", provider.ID)
		}
		if len(provider.Events) != expected {
			t.Fatalf("%s has %d events, want %d", provider.ID, len(provider.Events), expected)
		}
	}
	if len(Providers) != len(want) {
		t.Fatalf("%d providers registered, want %d", len(Providers), len(want))
	}
}
