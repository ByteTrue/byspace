package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/server"
)

func TestHostCLIManagesConnectedHostsOverOwnerIPC(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BYSPACE_HOME", home)
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_PASSWORD", "")
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: home, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ownerLn, err := server.StartOwnerListener(home)
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := &http.Server{Handler: srv, ConnContext: server.OwnerConnContext}
	go func() { _ = httpSrv.Serve(ownerLn) }()
	t.Cleanup(func() {
		_ = httpSrv.Close()
		_ = ownerLn.Close()
	})
	addr := ownerLn.Endpoint()

	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		full := []string{args[0], "--addr", addr}
		full = append(full, args[1:]...)
		err := runHostCmd(full, &out)
		return out.String(), err
	}

	if _, err := run("add", "alice:example-secret@localhost:6767", "--json"); err == nil {
		t.Fatal("malformed connection must fail")
	} else if !strings.Contains(err.Error(), "invalid_connection") || strings.Contains(err.Error(), "example-secret") {
		t.Fatalf("malformed connection error = %v", err)
	}

	addedOut, err := run("add", "tcp://127.0.0.1:1?password=cli-secret", "--label", "CLI host", "--meta", "team=infra", "--json")
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if strings.Contains(addedOut, "cli-secret") {
		t.Fatalf("add output leaked connection secret: %s", addedOut)
	}
	var added map[string]any
	if err := json.Unmarshal([]byte(addedOut), &added); err != nil {
		t.Fatalf("add output not JSON: %v (%s)", err, addedOut)
	}
	registrationID, _ := added["registrationId"].(string)
	if !strings.HasPrefix(registrationID, "hst_") || added["label"] != "CLI host" {
		t.Fatalf("added host = %+v", added)
	}

	listOut, err := run("ls", "--json")
	if err != nil {
		t.Fatalf("ls: %v", err)
	}
	if strings.Contains(listOut, "cli-secret") {
		t.Fatalf("list output leaked connection secret: %s", listOut)
	}
	var listed []map[string]any
	if err := json.Unmarshal([]byte(listOut), &listed); err != nil || len(listed) != 1 {
		t.Fatalf("ls output = %s err=%v", listOut, err)
	}

	updateOut, err := run("update", registrationID, "--meta", "team=tools", "--meta", "other=value", "--remove-meta", "team", "--json")
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	var updated map[string]any
	if err := json.Unmarshal([]byte(updateOut), &updated); err != nil {
		t.Fatal(err)
	}
	metadata, _ := updated["metadata"].(map[string]any)
	if metadata["other"] != "value" {
		t.Fatalf("updated metadata = %+v", metadata)
	}
	if _, removed := metadata["team"]; removed {
		t.Fatalf("removed metadata still present: %+v", metadata)
	}

	disabledOut, err := run("disable", registrationID, "--json")
	if err != nil {
		t.Fatalf("disable: %v", err)
	}
	var disabled map[string]any
	_ = json.Unmarshal([]byte(disabledOut), &disabled)
	if disabled["enabled"] != false || disabled["status"] != "disabled" {
		t.Fatalf("disabled host = %+v", disabled)
	}

	inspectOut, err := run("inspect", registrationID, "--json")
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	var inspected map[string]any
	_ = json.Unmarshal([]byte(inspectOut), &inspected)
	if inspected["targetDescription"] != "tcp://127.0.0.1:1" || inspected["enabled"] != false {
		t.Fatalf("inspected host = %+v", inspected)
	}

	enabledOut, err := run("enable", registrationID, "--json")
	if err != nil {
		t.Fatalf("enable: %v", err)
	}
	var enabled map[string]any
	_ = json.Unmarshal([]byte(enabledOut), &enabled)
	if enabled["enabled"] != true {
		t.Fatalf("enabled host = %+v", enabled)
	}

	if _, err := run("rm", registrationID, "--json"); err != nil {
		t.Fatalf("rm: %v", err)
	}
	afterOut, err := run("ls", "--json")
	if err != nil {
		t.Fatalf("ls after rm: %v", err)
	}
	if strings.TrimSpace(afterOut) != "[]" {
		t.Fatalf("hosts after rm = %s", afterOut)
	}
}
