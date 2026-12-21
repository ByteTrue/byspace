package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

type catalogOpenCodeObservation struct {
	Args      []string `json:"args,omitempty"`
	Cwd       string   `json:"cwd,omitempty"`
	Profile   string   `json:"profile,omitempty"`
	URL       string   `json:"url,omitempty"`
	Method    string   `json:"method,omitempty"`
	Path      string   `json:"path,omitempty"`
	Directory string   `json:"directory,omitempty"`
}

// The helper binds only loopback and serves no sessions or prompts. Its log is
// outside the owned server home so shutdown can prove that home is removable.
func runCatalogOpenCodeHelper() {
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(9)
	}
	var logMu sync.Mutex
	record := func(observation catalogOpenCodeObservation) {
		logMu.Lock()
		defer logMu.Unlock()
		file, err := os.OpenFile(os.Getenv("BYSPACE_CATALOG_OPENCODE_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			fail(err)
		}
		if err := json.NewEncoder(file).Encode(observation); err != nil {
			fail(err)
		}
		if err := file.Close(); err != nil {
			fail(err)
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		fail(err)
	}
	args := os.Args[1:]
	profile := os.Getenv("BYSPACE_CATALOG_OPENCODE_PROFILE")
	record(catalogOpenCodeObservation{Args: args, Cwd: cwd, Profile: profile})
	prefix := []string{"-test.run=^TestCatalogSelectedLauncherHelper$", "--", "catalog-profile"}
	if len(args) < 4 || !slices.Equal(args[:3], prefix) || profile != "selected-profile" {
		fail(fmt.Errorf("unexpected launcher argv/env: %q / %q", args, profile))
	}
	operation := args[3:]
	if slices.Equal(operation, []string{"--version"}) {
		fmt.Println("1.0.0")
		return
	}
	if slices.Equal(operation, []string{"models"}) {
		if cwd != os.Getenv("BYSPACE_CATALOG_LAUNCH_CWD") {
			fail(fmt.Errorf("models cwd = %q", cwd))
		}
		fmt.Println("fixture/selected-opencode")
		return
	}
	if len(operation) != 3 || operation[0] != "serve" || operation[1] != "--port" || cwd != os.Getenv("BYSPACE_CATALOG_OPENCODE_HOME") {
		fail(fmt.Errorf("unexpected serve argv/cwd: %q / %q", operation, cwd))
	}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", operation[2]))
	if err != nil {
		fail(err)
	}
	record(catalogOpenCodeObservation{URL: "http://" + listener.Addr().String()})
	err = http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directory := r.URL.Query().Get("directory")
		record(catalogOpenCodeObservation{Method: r.Method, Path: r.URL.Path, Directory: directory})
		if r.Method != http.MethodGet {
			http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/session" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		if directory != os.Getenv("BYSPACE_CATALOG_LAUNCH_CWD") || len(r.URL.Query()) != 1 {
			http.Error(w, "unexpected workspace query", http.StatusBadRequest)
			return
		}
		if os.Getenv("BYSPACE_CATALOG_OPENCODE_SCENARIO") == "degraded" {
			http.Error(w, "controlled native catalog failure", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/provider":
			_, _ = w.Write([]byte(`{"all":[{"id":"fixture","models":{"selected-opencode":{"name":"Native fixture model","variants":{"high":{},"default":{}},"limit":{"context":12345}}}},{"id":"offline","models":{"hidden":{"name":"Do not list"}}}],"connected":["fixture"]}`))
		case "/agent":
			_, _ = w.Write([]byte(`[{"name":"review","description":"Native reviewer","mode":"primary"},{"name":"hidden","hidden":true},{"name":"child","mode":"subagent"}]`))
		case "/config":
			_, _ = w.Write([]byte(`{"default_agent":"review"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	fail(err)
}

func TestCatalogDiscoversOpenCodeEnvironmentLauncher(t *testing.T) {
	assertNoProbes := providerfixture.InstallSentinels(t)
	t.Cleanup(assertNoProbes)
	for _, scenario := range []string{"native", "degraded"} {
		t.Run(scenario, func(t *testing.T) {
			cwd, config := catalogSelectedLauncherConfig(t, "opencode")
			exe := config["command"].([]any)[0].(string)
			config["command"].([]any)[0] = filepath.Join(t.TempDir(), "must-not-launch")
			t.Setenv("FIXTURE_OPENCODE_COMMAND", exe)
			t.Setenv("OPENCODE_SERVER_URL", "")
			home := t.TempDir()
			serverHome := filepath.Join(home, "opencode-home")
			log := filepath.Join(t.TempDir(), "observations.jsonl")
			env := config["env"].(map[string]any)
			env["BYSPACE_CATALOG_OPENCODE_LOG"] = log
			env["BYSPACE_CATALOG_OPENCODE_HOME"] = serverHome
			env["BYSPACE_CATALOG_OPENCODE_PROFILE"] = "selected-profile"
			env["BYSPACE_CATALOG_OPENCODE_SCENARIO"] = scenario
			env["OPENCODE_SERVER_URL"] = ""
			env["OPENCODE_SERVER_PASSWORD"] = ""
			srv := newProviderCatalogCacheServer(home)
			srv.skipProviderCatalogWarmup = true
			srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"fixture-opencode": config}})
			t.Cleanup(providers.ShutdownOpenCodePool)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			catalog := srv.discoveredProviderCatalog(ctx, "fixture-opencode", cwd)
			if len(catalog.Models) != 1 || catalog.Models[0].ID != "fixture/selected-opencode" || !catalog.ModelsProvided || !catalog.ModesProvided {
				t.Fatalf("OpenCode catalog = %+v", catalog)
			}
			model := catalog.Models[0]
			if scenario == "native" {
				if catalog.Error != "" || model.Label != "Native fixture model" || model.ContextWindowMaxTokens != 12345 || len(model.ThinkingOptions) != 2 || model.ThinkingOptions[0].ID != "default" || model.ThinkingOptions[1].ID != "high" || catalog.DefaultModeID != "review" || len(catalog.Modes) != 1 || catalog.Modes[0].ID != "review" {
					t.Fatalf("native choices were lost: %+v", catalog)
				}
			} else if !strings.Contains(catalog.Error, "CLI-only listing") || !strings.Contains(catalog.Error, "controlled native catalog failure") || model.Label != "selected-opencode" || len(model.ThinkingOptions) != 0 || len(catalog.Modes) != 0 || catalog.DefaultModeID != "" {
				t.Fatalf("degraded catalog claimed native metadata: %+v", catalog)
			}
			providers.ShutdownOpenCodePool()
			observations, err := os.Open(log)
			if err != nil {
				t.Fatal(err)
			}
			defer observations.Close()
			var commands, paths []string
			var serverURL string
			scanner := bufio.NewScanner(observations)
			for scanner.Scan() {
				var observation catalogOpenCodeObservation
				if err := json.Unmarshal(scanner.Bytes(), &observation); err != nil {
					t.Fatal(err)
				}
				if len(observation.Args) > 0 {
					commands = append(commands, observation.Args[3])
					if observation.Profile != "selected-profile" {
						t.Errorf("profile env = %q", observation.Profile)
					}
					if observation.Args[3] == "serve" && observation.Cwd != serverHome || observation.Args[3] == "models" && observation.Cwd != cwd {
						t.Errorf("launcher cwd: %+v", observation)
					}
				}
				if observation.Method != "" {
					paths = append(paths, observation.Path)
					if observation.Method != http.MethodGet || observation.Path != "/session" && observation.Directory != cwd {
						t.Errorf("native HTTP request: %+v", observation)
					}
				}
				if observation.URL != "" {
					serverURL = observation.URL
				}
			}
			if err := scanner.Err(); err != nil {
				t.Fatal(err)
			}
			wantCommands := []string{"--version", "serve"}
			wantPaths := []string{"/session", "/provider", "/agent", "/config"}
			if scenario == "degraded" {
				wantCommands = append(wantCommands, "models")
				wantPaths = []string{"/session", "/provider"}
			}
			if !reflect.DeepEqual(commands, wantCommands) || !reflect.DeepEqual(paths, wantPaths) {
				t.Fatalf("launcher/HTTP observations = %v / %v; want %v / %v", commands, paths, wantCommands, wantPaths)
			}
			if serverURL == "" {
				t.Fatal("helper did not publish its owned loopback URL")
			}
			client := &http.Client{Timeout: 100 * time.Millisecond, Transport: &http.Transport{Proxy: nil}}
			defer client.CloseIdleConnections()
			deadline := time.Now().Add(5 * time.Second)
			for {
				response, err := client.Get(serverURL + "/session")
				if err != nil {
					break
				}
				response.Body.Close()
				if time.Now().After(deadline) {
					t.Fatal("owned helper still answers after pool shutdown")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := os.RemoveAll(serverHome); err != nil {
				t.Fatalf("owned server home remains locked after shutdown: %v", err)
			}
			if _, err := os.Stat(serverHome); !os.IsNotExist(err) {
				t.Fatalf("owned server home remains after removal: %v", err)
			}
		})
	}
}
