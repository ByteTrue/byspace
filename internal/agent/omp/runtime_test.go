package omp

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestOMPProtocolHelperProcess(t *testing.T) {
	if os.Getenv("BYSPACE_OMP_PROTOCOL_HELPER") != "1" {
		return
	}
	argsPath := os.Getenv("BYSPACE_OMP_ARGS_PATH")
	if argsPath != "" {
		_ = os.WriteFile(argsPath, []byte(strings.Join(os.Args, "\n")), 0o600)
	}
	_, _ = os.Stdout.WriteString(`{"type":"ready","protocolVersion":1,"supportedProtocolVersions":[1,2],"maxFrameBytes":1048576,"maxReassembledFrameBytes":67108864}` + "\n")
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var request map[string]any
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			continue
		}
		if request["type"] == "negotiate_protocol" {
			_ = encoder.Encode(map[string]any{
				"type": "response", "id": request["id"], "command": "negotiate_protocol",
				"success": true, "data": map[string]any{"protocolVersion": 2},
			})
		}
	}
	os.Exit(0)
}

func TestStartOMPCompletesNativeHandshake(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argsPath := filepath.Join(t.TempDir(), "args.txt")
	env := append(os.Environ(), "BYSPACE_OMP_PROTOCOL_HELPER=1", "BYSPACE_OMP_ARGS_PATH="+argsPath)
	transport, err := Start(t.Context(), binary, []string{"-test.run=^TestOMPProtocolHelperProcess$", "--"}, t.TempDir(), env, "session-1", false, "provider/model", "high", nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := transport.Close(); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--mode", "rpc-ui", "--model", "provider/model", "--thinking", "high", "--session", "session-1"} {
		if !strings.Contains(string(args), flag) {
			t.Errorf("OMP argv missing %q: %s", flag, args)
		}
	}
	if strings.Contains(string(args), "--acp") {
		t.Fatalf("OMP launch included ACP flag: %s", args)
	}
}

func TestStartOMPDoesNotLoseImmediateReady(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "BYSPACE_OMP_PROTOCOL_HELPER=1")
	// The deadline includes Windows cold process startup, not only delivery of ready.
	// A dropped immediate event still times out; a loaded host must not fail at 300ms.
	for i := 0; i < 12; i++ {
		transport, err := Start(t.Context(), binary, []string{"-test.run=^TestOMPProtocolHelperProcess$", "--"}, t.TempDir(), env, "", false, "", "", nil, 3*time.Second)
		if err != nil {
			t.Fatalf("iteration %d: %v", i, err)
		}
		if err := transport.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBuildLaunchArgsPreservesExplicitMode(t *testing.T) {
	got := BuildLaunchArgs([]string{"omp", "--mode=rpc-ui"}, "", true, "", "", nil)
	want := []string{"omp", "--mode=rpc-ui", "--no-session"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv = %#v, want %#v", got, want)
	}
}
