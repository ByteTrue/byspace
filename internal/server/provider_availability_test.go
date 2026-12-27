package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

// This subprocess accepts only a version probe; model/session discovery is a test failure.
func TestProviderAvailabilityProcess(t *testing.T) {
	if os.Getenv("BYSPACE_AVAILABILITY_FIXTURE") != "1" {
		return
	}
	args := os.Args
	if args[len(args)-1] != "--version" {
		os.Exit(91)
	}
	log, err := os.OpenFile(os.Getenv("BYSPACE_AVAILABILITY_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(92)
	}
	fmt.Fprintln(log, "version")
	log.Close()
	mode, _ := os.ReadFile(os.Getenv("BYSPACE_AVAILABILITY_MODE"))
	if string(mode) == "fail" {
		os.Exit(7)
	}
	if string(mode) == "block" {
		for {
			if _, err := os.Stat(os.Getenv("BYSPACE_AVAILABILITY_RELEASE")); err == nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
	}
	fmt.Println("fixture 1.2.3")
	os.Exit(0)
}

func availabilityFixture(t *testing.T) (map[string]any, string, string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	log, mode, release := filepath.Join(dir, "log"), filepath.Join(dir, "mode"), filepath.Join(dir, "release")
	return map[string]any{
		"enabled": true,
		"extends": "codex", "command": []any{exe, "-test.run=^TestProviderAvailabilityProcess$", "--"},
		"env": map[string]any{"BYSPACE_AVAILABILITY_FIXTURE": "1", "BYSPACE_AVAILABILITY_LOG": log, "BYSPACE_AVAILABILITY_MODE": mode, "BYSPACE_AVAILABILITY_RELEASE": release},
	}, log, mode, release
}

func availabilityRPC(t *testing.T, srv *Server, ctx context.Context, kind string, fields map[string]any) map[string]any {
	t.Helper()
	request := map[string]any{"type": kind, "requestId": "availability-test"}
	for key, value := range fields {
		request[key] = value
	}
	raw, _ := json.Marshal(request)
	sink := &recordingSink{}
	srv.handleSessionMessage(ctx, sink, raw)
	for _, frame := range decodeRecordedMessages(t, sink) {
		message := frame["message"].(map[string]any)
		if message["type"] == strings.TrimSuffix(kind, "request")+"response" {
			return message["payload"].(map[string]any)
		}
	}
	t.Fatalf("missing %s response", kind)
	return nil
}
func availabilityRows(t *testing.T, payload map[string]any) map[string]map[string]any {
	t.Helper()
	rows := map[string]map[string]any{}
	for _, raw := range payload["providers"].([]any) {
		row := raw.(map[string]any)
		rows[row["provider"].(string)] = row
	}
	return rows
}
func TestPublicProviderAvailabilityIncludesEnabledOptInRuntimes(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	omp, ompLog, _, _ := availabilityFixture(t)
	muse, museLog, _, _ := availabilityFixture(t)
	omp["extends"] = "omp"
	muse["extends"] = "muse"
	t.Setenv("OMP_COMMAND", "")
	t.Setenv("MUSE_COMMAND", "")
	configureAvailability(t, srv, map[string]any{"omp": omp, "muse": muse})
	rows := availabilityRows(t, availabilityRPC(t, srv, t.Context(), "provider.availability.list.request", nil))
	if rows["omp"]["available"] != true || rows["muse"]["available"] != true {
		t.Fatalf("configured native opt-ins unavailable: %#v", rows)
	}
	if availabilityInvocations(t, ompLog) != 1 || availabilityInvocations(t, museLog) != 1 {
		t.Fatal("opt-in availability did not use each configured launcher")
	}
}

func TestPublicProviderAvailabilityUsesConfiguredLaunches(t *testing.T) {
	noAmbient := providerfixture.InstallSentinels(t)
	srv := newCoordinatedCatalogServer(t)
	config, log, _, _ := availabilityFixture(t)
	entries := providersFromConfig(srv.store.LoadDaemonConfig())
	entries["fixture"] = config
	entries["omp"] = map[string]any{"enabled": false, "command": []any{"must-not-run"}}
	entries["missing"] = map[string]any{"extends": "acp", "command": []any{filepath.Join(t.TempDir(), "absent")}}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": entries}); err != nil {
		t.Fatal(err)
	}
	rows := availabilityRows(t, availabilityRPC(t, srv, t.Context(), "provider.availability.list.request", nil))
	if rows["fixture"]["available"] != true {
		t.Fatalf("configured provider missing/unavailable: %#v", rows)
	}
	if rows["missing"]["available"] != false || rows["omp"]["available"] != false {
		t.Fatalf("missing/disabled reported available: %#v", rows)
	}
	if _, ok := rows["muse"]; ok {
		t.Fatal("unconfigured opt-in provider listed")
	}
	content, err := os.ReadFile(log)
	if err != nil || string(content) != "version\n" {
		t.Fatalf("expected one selected version probe: %q %v", content, err)
	}
	status := availabilityRows(t, availabilityRPC(t, srv, t.Context(), "daemon.get_status.request", nil))
	if !reflect.DeepEqual(status, rows) {
		t.Fatalf("status differs: %#v vs %#v", status, rows)
	}
	srv.Close()
	noAmbient()
}
