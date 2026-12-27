package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// The real session factory must honor the configured command tail, environment,
// model and working directory without writing a transcript for the helper turn.
func TestMetadataPiHelper(t *testing.T) {
	dir := os.Getenv("BYSPACE_TEST_METADATA_CWD")
	if dir == "" {
		return
	}
	cwd, err := os.Getwd()
	if err != nil || cwd != dir || !slices.Contains(os.Args, "--no-session") || !slices.Contains(os.Args, "fixture-model") {
		os.Exit(3)
	}
	out := json.NewEncoder(os.Stdout)
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct{ ID, Type, Message string }
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(4)
		}
		_ = out.Encode(map[string]any{"type": "response", "id": req.ID, "command": req.Type, "success": true, "data": map[string]any{"sessionId": "metadata"}})
		if req.Type != "prompt" {
			continue
		}
		if !strings.Contains(req.Message, "Use a short title") || !strings.Contains(req.Message, "redirects to a 404") {
			os.Exit(5)
		}
		reply := "fix: redirect"
		if strings.Contains(req.Message, "Material:") {
			reply = `{"title":"Fix redirect","branch":"fix-redirect"}`
		} else if strings.Contains(req.Message, "PR fixture") {
			reply = `{"title":"Fix redirect","body":"Routing"}`
		}
		fmt.Println(`{"type":"agent_start"}`)
		fmt.Println(`{"type":"message_start","message":{"role":"assistant","content":[]}}`)
		_ = out.Encode(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": []any{map[string]any{"type": "text", "text": reply}}}})
		fmt.Println(`{"type":"agent_end","willRetry":false}`)
		fmt.Println(`{"type":"agent_settled"}`)
	}
	os.Exit(0)
}

func TestMetadataGenerationHonorsDisabledDefaultAndCancellation(t *testing.T) {
	s := newIsolatedTestServer(t, t.TempDir())
	if err := s.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"pi": map[string]any{"enabled": false}}}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := s.generateCommitMessage(t.Context(), dir, "diff"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled default = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.generateCommitMessage(ctx, dir, "diff"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled = %v", err)
	}
}

func TestMetadataGenerationUsesSelectedAdapter(t *testing.T) {
	s := newIsolatedTestServer(t, t.TempDir())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := s.store.SaveDaemonConfig(map[string]any{
		"providers": map[string]any{
			"writer": map[string]any{
				"extends": "pi",
				"command": []any{exe, "-test.run=^TestMetadataPiHelper$", "--"},
				"env":     map[string]any{"BYSPACE_TEST_METADATA_CWD": dir},
			},
			"team": map[string]any{"extends": "writer"},
		},
		"metadataGeneration": map[string]any{
			"instructions": "Use a short title",
			"providers":    []any{map[string]any{"provider": "missing"}, map[string]any{"provider": "team", "model": "fixture-model"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const material = "The login page redirects to a 404 after sign-in"
	title, err := s.namingGeneratorForCwd(dir).Generate(ctx, namingSeed(material))
	if err != nil || title.Title != "Fix redirect" || title.Branch != "fix-redirect" {
		t.Fatalf("title = %+v, %v", title, err)
	}
	line, err := s.generateCommitMessage(ctx, dir, material)
	if err != nil || line != "fix: redirect" {
		t.Fatalf("commit = %q, %v", line, err)
	}
	pr, err := s.generatePRText(ctx, dir, "PR fixture: "+material)
	if err != nil || pr.Title != "Fix redirect" || pr.Body != "Routing" {
		t.Fatalf("PR = %+v, %v", pr, err)
	}
}
