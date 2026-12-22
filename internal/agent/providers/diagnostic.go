package providers

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ByteTrue/byspace/internal/execres"
)

// BuildProviderDiagnostic renders the text the provider sheet's Diagnostic action shows.
//
// It reports what the daemon actually resolved, not a verdict. That distinction is the whole point:
// "Pi is healthy" was a hardcoded answer, and the real failure ("installed under ~/.pi, missing from
// this daemon's PATH") only becomes visible when the command, its resolved path and the search dirs
// are printed.
func BuildProviderDiagnostic(ctx context.Context, providerID, piCommandOverride string, cfg map[string]any) string {
	id := strings.TrimSpace(providerID)
	if id == "" {
		id = "pi"
	}
	launch := LaunchConfig{Provider: id, ProviderConfig: cfg, Env: acpConformanceEnvironment(cfg)}
	if id == "pi" && configStringField(cfg, "extends") != "acp" {
		launch.CommandOverride = piCommandOverride
	}
	spec, command, argv, err := ProviderCommandForLaunch(launch)
	if err != nil {
		return err.Error()
	}
	lines := []string{spec.Label + " (" + id + ")", "  Command: " + command}
	if cfg["enabled"] == false {
		return strings.Join(append(lines, "  Version: not run (provider disabled)"), "\n")
	}
	if isAntigravity(id) {
		return agyDiagnostic(ctx, id, cfg)
	}
	if spec.Protocol == "opencode-http" && configStringField(cfg, "extends") != "acp" {
		command = strings.TrimSuffix(command, " acp")
	}
	resolved := execres.LookupEnv(command, launch.Env)
	if _, err := os.Stat(resolved); err != nil {
		resolved = ""
	}
	if resolved == "" {
		lines = append(lines, "  Resolved path: not found", "  Version: not run")
	} else {
		lines = append(lines, "  Resolved path: "+resolved)
		version, err := execres.VersionWithArgs(ctx, resolved, providerVersionPrefix(spec, argv, cfg), launch.Env)
		if err != nil || version == "" {
			lines = append(lines, "  Version: (--version failed)")
		} else {
			lines = append(lines, "  Version: "+version)
		}
	}
	if !strings.ContainsAny(command, "/\\") {
		matches := execres.EnumerateEnv(command, launch.Env)
		if len(matches) == 0 {
			lines = append(lines, "  PATH matches: none")
		} else {
			lines = append(lines, "  PATH matches: "+strings.Join(matches, "\n    "))
		}
	}
	lines = append(lines, "  Daemon PATH: "+os.Getenv("PATH"))
	for _, row := range providerConfigRows(id) {
		lines = append(lines, "  "+row[0]+": "+row[1])
	}
	return strings.Join(lines, "\n")
}

// providerConfigRows reports the files whose contents select models or credentials for a provider.
//
// Only locations that exist as documented contracts belong here. Claude and Pi read these files
// themselves; naming the exact path is what lets a user check the file the daemon did not read.
func providerConfigRows(providerID string) [][2]string {
	home, _ := os.UserHomeDir()
	rows := make([][2]string, 0, 2)
	switch providerID {
	case "pi":
		path := filepath.Join(home, ".pi", "agent", "auth.json")
		rows = append(rows, [2]string{"Auth config (" + path + ")", filePresence(path)})
	case "claude":
		path := filepath.Join(resolveClaudeConfigDir(""), "settings.json")
		rows = append(rows, [2]string{"Settings (" + path + ")", filePresence(path)})
		if models := ClaudeCatalogSettings(nil).Models; len(models) > 0 {
			rows = append(rows, [2]string{"Models from settings", strconv.Itoa(len(models))})
		}
	}
	return rows
}

func filePresence(path string) string {
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return "found"
	}
	return "not found"
}
