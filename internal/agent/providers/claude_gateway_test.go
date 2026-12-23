package providers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestClaudeGatewayPickerUsesConfiguredModels(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	settings := `{"env":{"ANTHROPIC_BASE_URL":"http://localhost:3425/","ANTHROPIC_DEFAULT_SONNET_MODEL":"deepseek/deepseek-flash[1m]"},"modelPicker":{"options":[{"model":"deepseek/deepseek-flash[1m]","label":"DeepSeek"},{"model":"Qwen/Qwen3.8-Flash-Next"}]}}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	models := ClaudeModelsWithSettings(nil)
	if len(models) != 2 || models[0].ID != "deepseek/deepseek-flash[1m]" || !models[0].IsDefault || models[0].Label != "DeepSeek" || models[1].ID != "Qwen/Qwen3.8-Flash-Next" {
		t.Fatalf("unexpected gateway catalog: %+v", models)
	}
}

func TestClaudeGatewayProfileUsesItsOwnPicker(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	dir := t.TempDir()
	settings := `{"model":"vendor/second","modelPicker":{"options":[{"model":"vendor/first"},{"model":"vendor/second","label":"Second"}]}}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"extends": "claude", "command": []any{mustTestExecutable(t)}, "env": map[string]any{"CLAUDE_CONFIG_DIR": dir, "ANTHROPIC_BASE_URL": "https://gateway.invalid"}}
	for _, entry := range BuildSnapshotEntries(nil, "", isolatedCatalogConfig(t, map[string]any{"gateway": cfg})) {
		if entry["provider"] != "gateway" {
			continue
		}
		models, _ := entry["models"].([]sdk.CatalogModel)
		if len(models) != 2 || models[0].ID != "vendor/first" || models[0].IsDefault || !models[1].IsDefault || models[1].Label != "Second" || models[1].Provider != "gateway" {
			t.Fatalf("unexpected profile catalog: %+v", models)
		}
		return
	}
	t.Fatal("missing gateway")
}

func TestClaudeGatewayOfficialEndpointKeepsManifest(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv("ANTHROPIC_BASE_URL", "https://api.anthropic.com/")
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"modelPicker":{"options":[{"model":"vendor/one"}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if n := len(ClaudeModelsWithSettings(nil)); n != len(ClaudeManifestModelsForVersion("", map[string]struct{}{}))+1 {
		t.Fatalf("official catalog size = %d", n)
	}
}

// The native JSONL has no daemon result row. Keep one visible failure on resume.
func TestClaudeTranscriptRestoresSyntheticFailureOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	data := `{"type":"user","message":{"content":"hello"}}
{"type":"assistant","error":"model_not_found","isApiErrorMessage":true,"message":{"model":"<synthetic>","content":[{"type":"text","text":"Model not found"}]}}
{"type":"assistant","message":{"model":"vendor/model","content":[{"type":"text","text":"OK"}]}}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	entries, err := LoadClaudeTimelineFromJSONL(path)
	if err != nil || len(entries) != 3 || entries[1].Item.Text != "[System Error] Model not found" || entries[2].Item.Text != "OK" {
		t.Fatalf("replay = %+v, %v", entries, err)
	}
}

func TestClaudeResumeNativeTranscriptByID(t *testing.T) {
	id := newClaudeSessionID()
	for _, handle := range []string{id, filepath.Join(t.TempDir(), id+".jsonl")} {
		args := claudeLaunchArgs(LaunchConfig{SessionHandle: handle})
		if !strings.Contains(strings.Join(args, "\x00"), "--resume\x00"+id) {
			t.Errorf("handle %q: CLI must resume the same session, got %v", handle, args)
		}
	}
	if args := claudeLaunchArgs(LaunchConfig{SessionHandle: "export.jsonl"}); strings.Contains(strings.Join(args, " "), "--resume") {
		t.Errorf("arbitrary export passed to --resume: %v", args)
	}
}

func TestClaudeSyntheticFailureNotRepeatedAsAssistantProse(t *testing.T) {
	s := &ClaudeSession{status: "running", activeTurnID: "turn_1"}
	const text = "There's an issue with the selected model (deepseek-flash[1m])."
	s.handleRawEvent(map[string]any{"type": "assistant", "error": "model_not_found", "message": map[string]any{"id": "msg_1", "model": "<synthetic>", "content": []any{map[string]any{"type": "text", "text": text}}}})
	s.handleRawEvent(map[string]any{"type": "result", "is_error": true, "result": text})
	if len(s.Timeline()) != 0 || s.LastError() != text {
		t.Fatalf("expected only the terminal failure, timeline=%v err=%q", s.Timeline(), s.LastError())
	}
}
