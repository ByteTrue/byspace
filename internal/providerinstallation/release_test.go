package providerinstallation_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/providerinstallation"
)

type releaseTransport func(*http.Request) (*http.Response, error)

func (f releaseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCodexThrottledReleaseUsesValidatedTagRedirect(t *testing.T) {
	for _, location := range []string{"https://github.com/openai/codex/releases/tag/rust-v0.168.0", "https://example.invalid/releases/tag/rust-v0.168.0"} {
		t.Run(location, func(t *testing.T) {
			var methods []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				methods = append(methods, r.Method)
				if r.Method == http.MethodHead {
					w.Header().Set("Location", location)
					w.WriteHeader(http.StatusFound)
					return
				}
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.WriteHeader(http.StatusForbidden)
			}))
			defer server.Close()
			client := &http.Client{Transport: releaseTransport(func(r *http.Request) (*http.Response, error) {
				local := r.Clone(r.Context())
				local.URL, _ = url.Parse(server.URL)
				return http.DefaultTransport.RoundTrip(local)
			})}
			launch, _ := fixture(t, "codex", "codex-cli 0.165.0")
			service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }, HTTPClient: client})
			defer service.Close()
			check, err := service.Check(context.Background(), "codex", false)
			if err != nil {
				t.Fatal(err)
			}
			want := "error"
			if strings.HasPrefix(location, "https://github.com/") {
				want = "available"
			}
			if check.Status != want {
				t.Fatalf("redirect check = %+v", check)
			}
			if strings.Join(methods, ",") != "GET,HEAD" {
				t.Fatalf("requests = %v", methods)
			}
		})
	}
}

func TestProviderReleaseSourcesThroughLocalHTTP(t *testing.T) {
	// An inherited isolated directory must not beat the per-launch directory.
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	for _, tt := range []struct{ kind, banner, address, body string }{
		{"claude", "2.1.323 (Claude Code)", "downloads.claude.ai/claude-code-releases/stable", "2.1.324"},
		{"codex", "codex-cli 0.165.0", "api.github.com/repos/openai/codex/releases/latest", `{"tag_name":"rust-v0.168.0"}`},
		{"pi", "1.3.0", "pi.dev/api/latest-version", `{"version":"1.5.2"}`},
		{"hoplite", "1.4.0", "hoplite.sh/downloads/latest.json", `{"version":"1.5.0"}`},
		{"muse", "Muse 1.4.18 (1.4.18-R8587.1)", "api.meta.ai/muse-code/channels/muse-preview", `{"version":"1.4.18-R8588.1"}`},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tt.body) }))
			defer server.Close()
			target, _ := url.Parse(server.URL)
			var called string
			client := &http.Client{Transport: releaseTransport(func(request *http.Request) (*http.Response, error) {
				called = request.URL.Host + request.URL.EscapedPath()
				local := request.Clone(request.Context())
				copyURL := *request.URL
				copyURL.Scheme = target.Scheme
				copyURL.Host = target.Host
				local.URL = &copyURL
				local.Host = target.Host
				return http.DefaultTransport.RoundTrip(local)
			})}
			launch, _ := fixture(t, tt.kind, tt.banner)
			config := t.TempDir()
			if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(`{"autoUpdatesChannel":"stable"}`), 0600); err != nil {
				t.Fatal(err)
			}
			launch.Env = append(launch.Env, "CLAUDE_CONFIG_DIR="+config, "MUSE_CHANNEL=muse-preview")
			service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }, HTTPClient: client})
			defer service.Close()
			check, err := service.Check(context.Background(), tt.kind, false)
			if err != nil || check.Status != "available" {
				t.Fatalf("check = %+v, %v", check, err)
			}
			if called != tt.address {
				t.Fatalf("release address = %q, want %q", called, tt.address)
			}
		})
	}
}
func TestInconclusiveChecksDoNotConsultReleaseSource(t *testing.T) {
	for _, tt := range []struct{ kind, banner, environment string }{
		{"claude", "cux 0.4.1", ""}, {"hoplite", "1.4.0", "HOPLITE_NO_UPDATE_CHECK=1"}, {"muse", "Muse 1.4.18", ""},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			launch, _ := fixture(t, tt.kind, tt.banner)
			if tt.environment != "" {
				launch.Env = append(launch.Env, tt.environment)
			}
			service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }, ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) {
				t.Error("inconclusive local state must not consult release source")
				return "", nil
			}})
			defer service.Close()
			check, err := service.Check(context.Background(), tt.kind, false)
			if err != nil || check.Status != "unknown" {
				t.Fatalf("check = %+v, %v", check, err)
			}
		})
	}
}
func TestReleaseErrorsRemainVisible(t *testing.T) {
	for _, body := range []string{`{"version":123}`, strings.Repeat("x", 65537)} {
		t.Run(fmt.Sprint(len(body)), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
			defer server.Close()
			launch, _ := fixture(t, "pi", "1.3.0")
			client := &http.Client{Transport: releaseTransport(func(r *http.Request) (*http.Response, error) {
				local := r.Clone(r.Context())
				local.URL, _ = url.Parse(server.URL)
				return http.DefaultTransport.RoundTrip(local)
			})}
			service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }, HTTPClient: client})
			defer service.Close()
			check, err := service.Check(context.Background(), "pi", false)
			if err != nil || check.Status != "error" || check.Message == "" {
				t.Fatalf("error = %+v, %v", check, err)
			}
		})
	}
}
