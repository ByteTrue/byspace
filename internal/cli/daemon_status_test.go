package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/relay"
	"github.com/ByteTrue/byspace/internal/server"
)

// Status diagnoses the CLI host, not the daemon's configured provider commands.
// Cover every built-in name before the host PATH; leaving one out can run a real
// installation even when the daemon itself uses isolatedCLIServerOptions.
func installCLIHealthExecutables(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	_, source, _, _ := runtime.Caller(0)
	binary := filepath.Join(dir, "health-fixture")
	extension := ""
	if runtime.GOOS == "windows" {
		extension = ".exe"
		binary += extension
	}
	cmd := exec.Command("go", "build", "-p", "1", "-o", binary, filepath.Join(filepath.Dir(source), "testdata", "provider-health.go"))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build CLI health fixture: %v\n%s", err, output)
	}
	data, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	commands := make(map[string]bool)
	for _, spec := range providers.BuiltinProviders() {
		path := filepath.Join(dir, spec.Binary+extension)
		if err := os.WriteFile(path, data, 0o755); err != nil {
			t.Fatal(err)
		}
		writeCLIHealthResponse(t, path, "2.0.10\n", "", 0)
		commands[path] = true
	}
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "BYSPACE_HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "OMP_HOME", "PI_CODING_AGENT_DIR"} {
		t.Setenv(key, home)
	}
	for _, key := range []string{"BYSPACE_HOST", "BYSPACE_AGENT_ID", "BYSPACE_AGENT_CREDENTIAL", "BYSPACE_PASSWORD", "OPENCODE_SERVER_URL", "OPENCODE_SERVER_PASSWORD"} {
		t.Setenv(key, "")
	}
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if runtime.GOOS == "windows" {
		t.Setenv("PATHEXT", ".EXE;.CMD;.BAT;.COM")
	}
	t.Cleanup(func() {
		data, err := os.ReadFile(filepath.Join(dir, "invocations.jsonl"))
		if os.IsNotExist(err) {
			return // A stopped daemon does not print provider health.
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var args []string
			if err := json.Unmarshal([]byte(line), &args); err != nil {
				t.Fatal(err)
			}
			if len(args) != 2 || !commands[args[0]] || args[1] != "--version" {
				t.Errorf("CLI health fixture invoked outside version diagnostics: %v", args)
			}
		}
	})
	return dir
}

func writeCLIHealthResponse(t *testing.T, executable, stdout, stderr string, exitCode int) {
	t.Helper()
	data, err := json.Marshal(struct {
		Stdout   string
		Stderr   string
		ExitCode int
	}{stdout, stderr, exitCode})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(executable+".json", data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDaemonStatusDistinguishesBrokenAndStderrVersions(t *testing.T) {
	dir := installCLIHealthExecutables(t)
	extension := ""
	if runtime.GOOS == "windows" {
		extension = ".exe"
	}
	writeCLIHealthResponse(t, filepath.Join(dir, "claude"+extension), "not a version\n", "broken installation\n", 1)
	writeCLIHealthResponse(t, filepath.Join(dir, "codex"+extension), "", "", 0)
	writeCLIHealthResponse(t, filepath.Join(dir, "opencode"+extension), "", "3.2.1\nrelease notes\n", 0)
	d := startUpdateDaemon(t, "9.9.9-test")

	var out, errOut bytes.Buffer
	if code := Main("9.9.9-test", []string{"daemon", "status", "--home", d.home, "--addr", d.addr}, &out, &errOut); code != 0 {
		t.Fatalf("daemon status failed (%d): %s", code, errOut.String())
	}
	for _, row := range []struct{ id, version string }{
		{"claude", "--version failed"},
		{"codex", "--version failed"},
		{"opencode", "3.2.1"},
	} {
		want := fmt.Sprintf("  %-16s %s (%s)\n", row.id, filepath.Join(dir, row.id+extension), row.version)
		if !strings.Contains(out.String(), want) {
			t.Fatalf("status omitted diagnostic %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "release notes") || strings.Contains(out.String(), "not a version") {
		t.Fatalf("status printed a changelog or a failed command's output:\n%s", out.String())
	}
}

func TestDaemonStatusReportsControlledProviderVersions(t *testing.T) {
	dir := installCLIHealthExecutables(t)
	d := startUpdateDaemon(t, "9.9.9-test")

	var out, errOut bytes.Buffer
	if code := Main("9.9.9-test", []string{"daemon", "status", "--home", d.home, "--addr", d.addr}, &out, &errOut); code != 0 {
		t.Fatalf("daemon status failed (%d): %s", code, errOut.String())
	}
	for _, spec := range providers.BuiltinProviders() {
		name := spec.Binary
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		want := fmt.Sprintf("  %-16s %s (2.0.10)\n", spec.ID, filepath.Join(dir, name))
		if !strings.Contains(out.String(), want) {
			t.Fatalf("status omitted controlled provider version %q:\n%s", want, out.String())
		}
	}
}

func TestDaemonStatusReportsLiveRelay(t *testing.T) {
	installCLIHealthExecutables(t)
	t.Setenv("BYSPACE_RELAY_ENDPOINT", "")
	local := httptest.NewServer(relay.NewServer(relay.Options{}))
	defer local.Close()
	offline := httptest.NewUnstartedServer(relay.NewServer(relay.Options{}))
	offlineAddr := offline.Listener.Addr().String()
	offline.Close()

	home := t.TempDir()
	writeHomeConfig(t, home, fmt.Sprintf(`{"version":1,"daemon":{"relayEndpoints":[
 {"id":"relay_smoke","label":"Deploy smoke relay","address":"relay.example:443","useTls":true,
 "internalAddress":%q,"internalUseTls":false,"enabled":true},
 {"id":"relay_off","label":"Disabled","address":"off.example:443","useTls":true,"enabled":false},
 {"id":"relay_offline","label":"Offline","address":%q,"useTls":false,"enabled":true}
 ]}}`, local.Listener.Addr().String(), offlineAddr))
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: home, Version: "9.9.9-test"}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	host := httptest.NewServer(srv)
	defer host.Close()

	// Deploy App waits for the first relay line before opening the pairing link.
	const connected = "relay     Deploy smoke relay  wss://relay.example:443  connected\n"
	offlineLine := "relay     Offline  ws://" + offlineAddr + "  not connected ("
	deadline := time.Now().Add(15 * time.Second)
	for {
		var out, errOut bytes.Buffer
		if code := Main("9.9.9-test", []string{"daemon", "status", "--home", home, "--addr", host.URL}, &out, &errOut); code != 0 {
			t.Fatalf("daemon status failed (%d): %s", code, errOut.String())
		}
		_, relayLines, _ := strings.Cut(out.String(), "\nrelay ")
		liveFirst := strings.HasPrefix("relay "+relayLines, connected+offlineLine)
		disabledHidden := !strings.Contains(relayLines, "relay     Disabled")
		if liveFirst && disabledHidden {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected connected and offline relay lines:\n%s", out.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}
