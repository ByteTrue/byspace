package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/proc"
)

func isAgy(provider string) bool { return provider == "agy" || provider == "antigravity" }

var agyVersionPattern = regexp.MustCompile(`\b(\d+)\.(\d+)\.(\d+)(?:[-+][\w.-]+)?`)
var agyVersions = struct {
	sync.Mutex
	entries map[string]agyVersionEntry
}{entries: make(map[string]agyVersionEntry)}

type agyVersionEntry struct {
	version string
	expires time.Time
}

type agyVersionOutput struct {
	bytes.Buffer
	truncated bool
}

func (b *agyVersionOutput) Write(p []byte) (int, error) {
	n := len(p)
	available := 8192 - b.Len()
	if n > available {
		b.truncated = true
		p = p[:available]
	}
	_, _ = b.Buffer.Write(p)
	return n, nil
}

// Include wrapper files and environment: two installations can share the same interpreter.
func agyVersionKey(bin string, prefix, env []string, cwd string) string {
	stableEnv := slices.Clone(env)
	slices.Sort(stableEnv)
	signature := []any{bin, prefix, stableEnv, cwd}
	for _, path := range append([]string{bin}, prefix...) {
		if stat, err := os.Stat(path); err == nil {
			signature = append(signature, path, stat.Size(), stat.ModTime().UnixNano())
		}
	}
	key, _ := json.Marshal(signature)
	return string(key)
}

func checkAgyVersion(ctx context.Context, bin string, args, env []string, cwd string) (string, error) {
	prefix := args
	if index := slices.Index(args, "acp"); index >= 0 {
		prefix = args[:index]
	}
	key := agyVersionKey(bin, prefix, env, cwd)
	agyVersions.Lock()
	cached := agyVersions.entries[key]
	agyVersions.Unlock()
	version := cached.version
	if time.Now().After(cached.expires) {
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cmd := proc.CommandContext(probeCtx, bin, append(append([]string(nil), prefix...), "--version")...)
		cmd.Env, cmd.Dir = env, cwd
		var output agyVersionOutput
		cmd.Stdout = &output
		if err := cmd.Run(); err != nil || output.truncated {
			return "", fmt.Errorf("Antigravity CLI did not report its version. Install Antigravity 1.5.1 or later.\n%s", agySignIn(env))
		}
		version = agyVersionPattern.FindString(output.String())
		if version == "" {
			return "", fmt.Errorf("Antigravity CLI did not report its version. Install Antigravity 1.5.1 or later.\n%s", agySignIn(env))
		}
		agyVersions.Lock()
		if len(agyVersions.entries) >= 32 {
			clear(agyVersions.entries)
		}
		agyVersions.entries[key] = agyVersionEntry{version: version, expires: time.Now().Add(5 * time.Minute)}
		agyVersions.Unlock()
	}
	parts := agyVersionPattern.FindStringSubmatch(version)
	major, _ := strconv.Atoi(parts[1])
	minor, _ := strconv.Atoi(parts[2])
	patch, _ := strconv.Atoi(parts[3])
	if major < 1 || major == 1 && (minor < 5 || minor == 5 && patch < 1) {
		return version, fmt.Errorf("Antigravity CLI %s is older than 1.5.1. Update Antigravity CLI to 1.5.1 or later (earlier versions restrict model access for ACP clients).\n%s", version, agySignIn(env))
	}
	return version, nil
}

func agySignIn(env []string) string {
	for _, name := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		for _, entry := range env {
			if strings.HasPrefix(entry, name+"=") && strings.TrimPrefix(entry, name+"=") != "" {
				return "SSH session: yes (" + name + ")\nSign-in: can differ from agy outside SSH"
			}
		}
	}
	return "SSH session: no\nSign-in: can differ from agy over SSH"
}

func agyDiagnostic(ctx context.Context, id string, config map[string]any) string {
	spec, bin, _ := resolveProviderLaunch(LaunchConfig{Provider: id, ProviderConfig: config})
	env := acpCatalogEnvironment(config)
	version, err := checkAgyVersion(ctx, bin, spec.DefaultArgs, env, "")
	lines := []string{"Antigravity (" + id + ")", "  Command: " + bin, "  Version: " + version}
	if err != nil {
		lines = append(lines, err.Error())
	} else {
		lines = append(lines, agySignIn(env))
	}
	return strings.Join(lines, "\n")
}

func agySessionMetadata(initialized map[string]any, prompt string) map[string]any {
	meta, _ := initialized["_meta"].(map[string]any)
	agy, _ := meta["antigravity"].(map[string]any)
	system, _ := agy["systemPrompt"].(map[string]any)
	if system["append"] != true || prompt == "" {
		return nil
	}
	return map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]any{"append": prompt}}}
}

var agyTrailingExecutorError = regexp.MustCompile(`\n⚠ ((?:agent executor error|failed to construct executor): [^\r\n]+)\n$`)
var agyStandaloneExecutorError = regexp.MustCompile(`^(?:⚠\x{FE0F}?\s*)?((?:agent executor error|failed to construct executor): [^\r\n]+)\n?$`)

func (s *ACPSession) agyTurnError(turnID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.timeline) - 1; i >= 0; i-- {
		entry := s.timeline[i]
		if entry.TurnID != turnID {
			continue
		}
		if entry.Item.Type != "assistant_message" {
			continue
		}
		match := agyTrailingExecutorError.FindStringSubmatch(entry.Item.Text)
		if match == nil {
			match = agyStandaloneExecutorError.FindStringSubmatch(entry.Item.Text)
		}
		if match != nil {
			return fmt.Errorf("%s", match[1])
		}
		return nil
	}
	return nil
}

func agyProviderSpec(id string) ProviderSpec {
	return ProviderSpec{ID: id, Label: "Antigravity", Description: "Antigravity CLI on your host", Binary: "agy", DefaultArgs: []string{"acp"}, Protocol: "acp", CatalogRefresh: CatalogRefreshOnDemand, DefaultModeID: "default", Modes: agyModes([]ModeDefinition{{ID: "default", Label: "Default"}}), Models: []sdk.CatalogModel{}}
}

// Auto is attended but can write outside the workspace. Its permission tier must not be
// inferred from its neutral display color. Plan asks before writes; it is not read-only.
func agyModes(native []ModeDefinition) []ModeDefinition {
	modes := slices.Clone(native)
	hasDefault := false
	for i := range modes {
		mode := &modes[i]
		mode.IsUnattended = false
		mode.ColorTier = ""
		switch mode.ID {
		case "default":
			mode.PermissionTier = "safe"
			mode.Icon = "Shield"
			mode.ColorTier = "safe"
			hasDefault = true
		case "plan":
			mode.PermissionTier = "safe"
			mode.Icon = "ShieldEllipsis"
			mode.ColorTier = "safe"
		case "accept-edits":
			mode.PermissionTier = "moderate"
			mode.Icon = "ShieldPlus"
			mode.ColorTier = "moderate"
		default:
			mode.PermissionTier = "dangerous"
			mode.Icon = "ShieldAlert"
		}
	}
	if hasDefault {
		modes = append(modes, ModeDefinition{ID: "full-access", Label: "Full access", Description: "Approve tool requests without asking.", PermissionTier: "dangerous", Icon: "ShieldOff", ColorTier: "dangerous", IsUnattended: true})
	}
	return modes
}

func (s *ACPSession) agyReportedModeLocked(native string) string {
	if native == "default" && s.autoAccept {
		return "full-access"
	}
	s.autoAccept = false
	return native
}

func (s *ACPSession) setAgyInitialMode(ctx context.Context, selected string) error {
	s.mu.Lock()
	choices := s.nativeModes
	if len(choices) == 0 {
		choices = acpOption(s.configOptions, "mode").choices
	}
	s.mu.Unlock()
	if selected == "" {
		selected = "default"
	}
	if len(choices) == 0 && selected == "default" {
		return nil
	}
	return s.setAgyMode(ctx, selected)
}

func (s *ACPSession) setAgyMode(ctx context.Context, selected string) error {
	native := selected
	if selected == "full-access" {
		s.mu.Lock()
		advertised := acpOption(s.configOptions, "mode").contains("default") || slices.ContainsFunc(s.nativeModes, func(mode ModeDefinition) bool { return mode.ID == "default" })
		s.mu.Unlock()
		if !advertised {
			return fmt.Errorf("Antigravity full-access requires the advertised default mode")
		}
		native = "default"
	}
	if err := s.setSelection(ctx, "mode", native); err != nil {
		return err
	}
	s.mu.Lock()
	s.autoAccept = selected == "full-access"
	s.modeID = selected
	s.mu.Unlock()
	return nil
}

func agyCommandKind(name string) string {
	switch name {
	case "goal", "compact", "schedule", "browser", "plan", "grill-me", "teamwork", "learn", "boost":
		return "command"
	default:
		return "skill"
	}
}
