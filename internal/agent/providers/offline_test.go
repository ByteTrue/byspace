package providers

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/testutil"
)

func ordinaryBoundaryOK() bool {
	for _, k := range []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR", "PI_CODING_AGENT_DIR", "BYSPACE_HOME", "HTTP_PROXY", "https_proxy", "ALL_PROXY", "no_proxy", "ANTHROPIC_API_KEY", "OPENAI_API_KEY"} {
		if _, ok := os.LookupEnv(k); ok {
			return false
		}
	}
	home := os.Getenv("HOME")
	if home == "" || home != os.Getenv("USERPROFILE") {
		return false
	}
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "LOCALAPPDATA", "APPDATA", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		root := os.Getenv(key)
		if rel, err := filepath.Rel(home, root); err != nil || !filepath.IsLocal(rel) {
			return false
		}
		if _, err := os.Stat(filepath.Join(root, "sentinel")); !os.IsNotExist(err) {
			return false
		}
	}
	return true
}

// An invalid port cannot connect even if a constructor loses its guard.
func refusesExternal(client *http.Client) bool {
	resp, err := client.Get("http://192.0.2.1:99999")
	if resp != nil {
		resp.Body.Close()
	}
	return errors.Is(err, testutil.ErrOffline)
}

func TestOrdinaryEnvironment(t *testing.T) {
	if !ordinaryBoundaryOK() {
		t.Fatal("ambient state survived")
	}
	if os.Getenv("BYSPACE_TEST_RECEIPT") != "1" {
		return
	}
	cmd := proc.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "BYSPACE_PROVIDER_HELPER=offline", "CODEX_TEST_OVERRIDE=owned")
	if err := cmd.Run(); err != nil {
		t.Fatal("helper boundary failed")
	}
	fmt.Println("receipt=" + os.Getenv("HOME"))
	t.Fatal("intentional failure after helper")
}

func TestOrdinaryExitAndCleanup(t *testing.T) {
	var homes sync.Map
	for _, name := range []string{"first", "second"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			file := filepath.Join(root, "sentinel")
			if err := os.WriteFile(file, []byte("unchanged"), 0600); err != nil {
				t.Fatal(err)
			}

			cmd := proc.Command(os.Args[0], "-test.run=^TestOrdinaryEnvironment$")
			cmd.Env = append(os.Environ(), "BYSPACE_TEST_RECEIPT=1")
			for _, k := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "BYSPACE_HOME", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "PI_CODING_AGENT_DIR", "HTTP_PROXY", "https_proxy", "ALL_PROXY", "no_proxy", "ANTHROPIC_API_KEY", "OPENAI_API_KEY"} {
				cmd.Env = append(cmd.Env, k+"="+root)
			}
			// Directly contaminate a fixture to prove it detects inherited state.
			control := proc.Command(os.Args[0])
			control.Env = append(cmd.Environ(), "BYSPACE_PROVIDER_HELPER=offline", "CODEX_TEST_OVERRIDE=owned")
			var rejected *exec.ExitError
			if !errors.As(control.Run(), &rejected) || rejected.ExitCode() != 2 {
				t.Fatal("insensitive helper control")
			}
			var exit *exec.ExitError
			out, err := cmd.Output()
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				t.Fatal("lost test exit status")
			}
			_, line, found := strings.Cut(string(out), "receipt=")
			home, _, _ := strings.Cut(line, "\n")
			if !found || home == "" {
				t.Fatal("helper did not complete")
			}
			if _, shared := homes.LoadOrStore(home, true); shared {
				t.Fatal("concurrent fixtures shared a home")
			}
			if _, err := os.Stat(home); !os.IsNotExist(err) {
				t.Fatal("temporary home leaked")
			}
			if data, err := os.ReadFile(file); err != nil || string(data) != "unchanged" {
				t.Fatal("sentinel changed")
			}
		})
	}
}

func TestOrdinaryProviderClients(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer srv.Close()
	for _, client := range []*http.Client{http.DefaultClient, {Transport: http.DefaultTransport.(*http.Transport).Clone()}, newOpenCodeHTTPClient(""), newOpenCodeStreamHTTPClient(""), NewExternalUsageReader(nil).client} {
		if !refusesExternal(client) {
			t.Error("missing pre-dial refusal")
		}
		resp, err := client.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Error("local fixture failed")
		}
	}
}
