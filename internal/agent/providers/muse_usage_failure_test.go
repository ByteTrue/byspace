package providers

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestMuseUsageFailuresDoNotExposePrivateNativeErrors(t *testing.T) {
	for _, scenario := range []string{"launch", "initialize", "usage/read", "payload"} {
		t.Run(scenario, func(t *testing.T) {
			command := []any{os.Args[0], "-test.run=^TestMuseUsageFailureFixture$", "--"}
			if scenario == "launch" {
				command = []any{filepath.Join(t.TempDir(), "private-account", "missing-muse")}
			}
			reports, err := FetchAccountUsageReports(t.Context(), LaunchConfig{
				Provider: "muse", ProviderConfig: map[string]any{"command": command},
				Env: append(os.Environ(), "BYSPACE_MUSE_USAGE_FAILURE="+scenario),
			})
			want := "Muse usage command failed; check the configured launch and sign-in, then retry."
			if scenario == "payload" {
				want = "Muse returned invalid account usage"
			}
			if err == nil || err.Error() != want || len(reports) != 0 {
				t.Fatalf("expected sanitized native failure without a report, got %+v, %v", reports, err)
			}
		})
	}
}

func TestMuseUsageFailureFixture(t *testing.T) {
	scenario := os.Getenv("BYSPACE_MUSE_USAGE_FAILURE")
	if scenario == "" {
		return
	}
	defer os.Exit(0)
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var request struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			os.Exit(9)
		}
		if request.ID == nil {
			continue
		}
		response := map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": map[string]any{}}
		if request.Method == scenario {
			delete(response, "result")
			response["error"] = map[string]any{"code": -32001, "message": "private-account token fixture-secret C:/private/account.json"}
		}
		if request.Method == "usage/read" && scenario == "payload" {
			response["result"] = map[string]any{"usage": "private-account token fixture-secret C:/private/account.json"}
		}
		if err := encoder.Encode(response); err != nil {
			os.Exit(10)
		}
	}
}
