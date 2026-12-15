package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestClaudeGatewayPickerUsesConfiguredModels(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	settings := `{"env":{"ANTHROPIC_BASE_URL":"http://localhost:3425/","ANTHROPIC_DEFAULT_SONNET_MODEL":"deepseek/deepseek-flash[1m]"},"modelPicker":{"options":[{"model":"deepseek/deepseek-flash[1m]","label":"DeepSeek"},{"model":"Qwen/Qwen3.8-Flash-Next"}]}}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	models := ClaudeModelsWithSettings()
	if len(models) != 2 || models[0].ID != "deepseek/deepseek-flash[1m]" || !models[0].IsDefault || models[0].Label != "DeepSeek" || models[1].ID != "Qwen/Qwen3.8-Flash-Next" {
		t.Fatalf("got %d models, first = %+v", len(models), models[0])
	}
}

func TestClaudeTranscriptSkipsSyntheticFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := []map[string]any{
		{"type": "system", "session_id": "session_1", "cwd": t.TempDir()},
		{"type": "assistant", "error": "model_not_found", "isApiErrorMessage": true, "message": map[string]any{
			"model": "<synthetic>", "content": []any{map[string]any{"type": "text", "text": "There's an issue with the selected model (deepseek-flash[1m])."}},
		}},
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if err := json.NewEncoder(file).Encode(row); err != nil {
			file.Close()
			t.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := LoadClaudeTimelineFromJSONL(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("synthetic failure was replayed: %+v", entries)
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
