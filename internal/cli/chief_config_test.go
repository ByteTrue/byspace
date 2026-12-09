package cli

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

func seedChiefConfig(t *testing.T, homeDir string, chiefBlock map[string]any) {
	t.Helper()
	store.New(homeDir).SaveDaemonConfig(map[string]any{"chief": chiefBlock})
}

func recordedChiefRequestCount(mock *mockChiefDaemon) int {
	mock.mu.Lock()
	defer mock.mu.Unlock()
	return len(mock.recorded)
}

func TestChiefConfigGetPrintsTheEffectiveSettings(t *testing.T) {
	homeDir := t.TempDir()
	seedChiefConfig(t, homeDir, map[string]any{
		"model":             "gpt-5-codex",
		"sessionTtlMinutes": 45,
		"heartbeat":         map[string]any{"enabled": false, "intervalMins": 20},
		"dream":             map[string]any{"intervalHours": 6, "cron": "0 3 * * *"},
		"telegram":          map[string]any{"enabled": true, "token": "tg-secret-token"},
	})

	code, stdout, stderr := runChiefCLI(t, "config", "get", "--home", homeDir)
	if code != 0 {
		t.Fatalf("config get: exit %d (stderr=%s)", code, stderr)
	}
	for _, want := range []string{
		"model: gpt-5-codex",
		"sessionTtlMinutes: 45",
		"heartbeat.enabled: false",
		"heartbeat.intervalMins: 20",
		"dream.intervalHours: 6",
		"dream.cron: 0 3 * * *",
		"dream.enabled: true",
		"timezoneMode: auto",
		"dream.modelOverride: (unset)",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("config get output is missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "tg-secret-token") {
		t.Fatalf("config get printed the Telegram token:\n%s", stdout)
	}

	code, stdout, stderr = runChiefCLI(t, "config", "get", "model", "--home", homeDir)
	if code != 0 {
		t.Fatalf("config get model: exit %d (stderr=%s)", code, stderr)
	}
	if strings.TrimSpace(stdout) != "gpt-5-codex" {
		t.Fatalf("config get model = %q, want the bare value", stdout)
	}

	code, stdout, stderr = runChiefCLI(t, "config", "get", "--json", "--home", homeDir)
	if code != 0 {
		t.Fatalf("config get --json: exit %d (stderr=%s)", code, stderr)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("config get --json is not JSON: %v (%s)", err, stdout)
	}
	if got["model"] != "gpt-5-codex" {
		t.Fatalf("json model = %#v", got["model"])
	}
	dream, _ := got["dream"].(map[string]any)
	if dream["intervalHours"] != float64(6) || dream["enabled"] != true {
		t.Fatalf("json dream = %#v", got["dream"])
	}
	if _, ok := got["telegram"]; ok {
		t.Fatalf("config get --json exposes the telegram block: %s", stdout)
	}
}

func TestChiefConfigGetRejectsAnUnknownKey(t *testing.T) {
	code, _, stderr := runChiefCLI(t, "config", "get", "provider", "--home", t.TempDir())
	if code == 0 {
		t.Fatal("config get provider should fail: provider is not a Chief setting")
	}
	if !strings.Contains(stderr, "provider") || !strings.Contains(stderr, "timezone") {
		t.Fatalf("the error should name the key and the known keys, got: %s", stderr)
	}
}

func TestChiefConfigSetSendsTheChiefPatchToTheDaemon(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		return mockChiefResponse{
			MessageType: "set_daemon_config_response",
			Payload: map[string]any{
				"requestId": req["requestId"],
				"config":    map[string]any{"chief": map[string]any{"telegram": map[string]any{"token": "tg-secret-token"}}},
			},
		}
	})

	code, stdout, stderr := runChiefCLI(t, "config", "set", "dream.enabled", "false", "--addr", mock.addr)
	if code != 0 {
		t.Fatalf("config set dream.enabled: exit %d (stderr=%s)", code, stderr)
	}
	if !strings.Contains(stdout, "dream.enabled") || !strings.Contains(stdout, "false") {
		t.Fatalf("config set should confirm what changed, got: %s", stdout)
	}
	req := mock.lastRequest(t).Request
	if req["type"] != "set_daemon_config_request" {
		t.Fatalf("request type = %v, want set_daemon_config_request", req["type"])
	}
	patch, _ := req["config"].(map[string]any)
	chiefBlock, _ := patch["chief"].(map[string]any)
	dream, _ := chiefBlock["dream"].(map[string]any)
	if v, ok := dream["enabled"].(bool); !ok || v {
		t.Fatalf("dream.enabled patch = %#v, want the boolean false", dream["enabled"])
	}
	if len(patch) != 1 || len(chiefBlock) != 1 || len(dream) != 1 {
		t.Fatalf("the patch must carry exactly the one changed key, got: %#v", patch)
	}

	if code, _, stderr = runChiefCLI(t, "config", "set", "heartbeat.intervalMins", "20", "--addr", mock.addr); code != 0 {
		t.Fatalf("config set heartbeat.intervalMins: exit %d (stderr=%s)", code, stderr)
	}
	req = mock.lastRequest(t).Request
	patch, _ = req["config"].(map[string]any)
	chiefBlock, _ = patch["chief"].(map[string]any)
	heartbeat, _ := chiefBlock["heartbeat"].(map[string]any)
	if heartbeat["intervalMins"] != float64(20) {
		t.Fatalf("heartbeat.intervalMins patch = %#v, want the number 20", heartbeat["intervalMins"])
	}

	if code, _, stderr = runChiefCLI(t, "config", "set", "model", "gpt-5-codex", "--addr", mock.addr); code != 0 {
		t.Fatalf("config set model: exit %d (stderr=%s)", code, stderr)
	}
	req = mock.lastRequest(t).Request
	patch, _ = req["config"].(map[string]any)
	chiefBlock, _ = patch["chief"].(map[string]any)
	if chiefBlock["model"] != "gpt-5-codex" {
		t.Fatalf("model patch = %#v", chiefBlock["model"])
	}

	// --json reports the change itself, not the daemon's whole config view, which carries the
	// Telegram token.
	code, stdout, stderr = runChiefCLI(t, "config", "set", "model", "gpt-5-codex", "--json", "--addr", mock.addr)
	if code != 0 {
		t.Fatalf("config set model --json: exit %d (stderr=%s)", code, stderr)
	}
	var changed map[string]any
	if err := json.Unmarshal([]byte(stdout), &changed); err != nil {
		t.Fatalf("config set --json is not JSON: %v (%s)", err, stdout)
	}
	if changed["key"] != "model" || changed["value"] != "gpt-5-codex" {
		t.Fatalf("config set --json = %#v", changed)
	}
	if strings.Contains(stdout, "tg-secret-token") {
		t.Fatalf("config set --json printed the Telegram token: %s", stdout)
	}
}

func TestChiefConfigSetSurfacesTheDaemonRejection(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		return mockChiefResponse{
			MessageType: "set_daemon_config_response",
			Payload: map[string]any{
				"requestId": req["requestId"],
				"error":     "dream.intervalHours must be a positive number",
			},
		}
	})

	code, _, stderr := runChiefCLI(t, "config", "set", "dream.intervalHours", "-1", "--addr", mock.addr)
	if code == 0 {
		t.Fatal("a rejected value must fail the command")
	}
	if !strings.Contains(stderr, "dream.intervalHours must be a positive number") {
		t.Fatalf("the daemon's message must reach the caller as it is, got: %s", stderr)
	}
	if strings.Contains(stderr, "could not reach") {
		t.Fatalf("a rejection is not an unreachable daemon, got: %s", stderr)
	}
}

func TestChiefConfigSetRefusesWhatTheDaemonWouldIgnore(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		return mockChiefResponse{
			MessageType: "set_daemon_config_response",
			Payload:     map[string]any{"requestId": req["requestId"], "config": map[string]any{}},
		}
	})

	for _, tc := range []struct{ key, value string }{
		{"provider", "codex"},
		{"dream.enabled", "maybe"},
		{"sessionTtlMinutes", "soon"},
		{"heartbeat.intervalMins", "1.5"},
	} {
		code, _, stderr := runChiefCLI(t, "config", "set", tc.key, tc.value, "--addr", mock.addr)
		if code == 0 {
			t.Fatalf("config set %s %s should fail", tc.key, tc.value)
		}
		if !strings.Contains(stderr, tc.key) {
			t.Fatalf("the error for %s should name the key, got: %s", tc.key, stderr)
		}
	}
	if n := recordedChiefRequestCount(mock); n != 0 {
		t.Fatalf("the CLI reached the daemon %d times for requests it should have refused", n)
	}
}

func TestChiefConfigSetFailsClearlyWithoutADaemon(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	code, _, stderr := runChiefCLI(t, "config", "set", "model", "gpt-5-codex", "--addr", addr)
	if code == 0 {
		t.Fatal("config set without a daemon must fail")
	}
	if !strings.Contains(stderr, "could not reach the BySpace daemon") {
		t.Fatalf("the failure should say the daemon is unreachable, got: %s", stderr)
	}
}

func TestMySkillReferencesOnlyDocumentedChiefCommands(t *testing.T) {
	wsDir := filepath.Join(t.TempDir(), "chief")
	if _, err := chief.EnsureWorkspace(wsDir); err != nil {
		t.Fatalf("ensure workspace: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(wsDir, ".agents", "skills", "my", "SKILL.md"))
	if err != nil {
		t.Fatalf("read the my skill: %v", err)
	}
	skill := string(data)

	documented := documentedChiefCommands(chiefUsageText)
	refs := chiefCommandsIn(skill)
	if len(refs) < 15 {
		t.Fatalf("expected the my skill to name the chief commands, found %d", len(refs))
	}
	for _, ref := range refs {
		if !documented[ref] {
			t.Errorf("the my skill tells the agent to run %q, which the chief usage does not document", ref)
		}
	}
	for _, key := range chiefSettingKeys() {
		if !strings.Contains(skill, "`"+key+"`") {
			t.Errorf("the my skill does not mention the settable key %q", key)
		}
	}
}

// chiefCommandTrimCutset is the punctuation around a command word inside backticks or a table cell.
const chiefCommandTrimCutset = "`.,;:|)"

// chiefCommandsIn returns every "byspace chief <group> [<sub>]" the text names, as "group" or
// "group sub".
func chiefCommandsIn(text string) []string {
	var refs []string
	for _, line := range strings.Split(text, "\n") {
		for _, segment := range strings.Split(line, "byspace chief")[1:] {
			fields := strings.Fields(segment)
			if len(fields) == 0 {
				continue
			}
			ref := strings.Trim(fields[0], chiefCommandTrimCutset)
			if !isPlainCommandWord(ref) {
				continue
			}
			if len(fields) > 1 {
				if sub := strings.Trim(fields[1], chiefCommandTrimCutset); isPlainCommandWord(sub) {
					ref += " " + sub
				}
			}
			refs = append(refs, ref)
		}
	}
	return refs
}

func isPlainCommandWord(word string) bool {
	if word == "" {
		return false
	}
	for _, r := range word {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// documentedChiefCommands collects the commands the chief usage text documents, as "group" and
// "group sub" entries.
func documentedChiefCommands(usage string) map[string]bool {
	documented := map[string]bool{}
	inSubcommands := false
	for _, raw := range strings.Split(usage, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasSuffix(line, "subcommands:") {
			inSubcommands = true
			continue
		}
		if strings.HasSuffix(line, ":") {
			inSubcommands = false
			continue
		}
		fields := strings.Fields(line)
		if strings.HasPrefix(line, "byspace chief ") {
			inSubcommands = false
			fields = fields[2:]
		} else if !inSubcommands || len(fields) < 2 {
			continue
		}
		documented[fields[0]] = true
		for _, field := range fields[1:] {
			for _, alt := range commandAlternatives(field) {
				documented[fields[0]+" "+alt] = true
			}
		}
	}
	return documented
}

// commandAlternatives reads one "<a|b>" or "(a|b)" token, or the plain word it is.
func commandAlternatives(field string) []string {
	if len(field) >= 2 && (field[0] == '<' || field[0] == '(') && (field[len(field)-1] == '>' || field[len(field)-1] == ')') {
		return strings.Split(field[1:len(field)-1], "|")
	}
	if isPlainCommandWord(field) {
		return []string{field}
	}
	return nil
}
