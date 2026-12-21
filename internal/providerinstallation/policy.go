package providerinstallation

import (
	"regexp"
	"strings"
)

type policy struct {
	install, update string
	args            []string
	check           string
}

var policies = map[string]policy{
	"claude":   {"https://code.claude.com/docs/en/setup#install-claude-code", "https://code.claude.com/docs/en/setup#update-claude-code", []string{"update"}, "release"},
	"codex":    {"https://developers.openai.com/codex/cli", "https://developers.openai.com/codex/cli", []string{"update"}, "release"},
	"pi":       {"https://pi.dev/docs/latest/quickstart", "https://pi.dev/docs/latest/quickstart", []string{"update", "--self"}, "release"},
	"opencode": {"https://opencode.ai/docs/", "", []string{"upgrade"}, ""},
	"copilot":  {"https://docs.github.com/en/copilot/how-tos/copilot-cli/set-up-copilot-cli/install-copilot-cli", "https://docs.github.com/en/copilot/reference/copilot-cli-reference/cli-command-reference", []string{"update"}, ""},
	"omp":      {"https://github.com/can1357/oh-my-pi#install", "https://github.com/can1357/oh-my-pi#install", []string{"update"}, "native"},
	"agy":      {"https://antigravity.google/docs/getting-started?tab=cli", "", nil, ""},
	"hoplite":  {"https://hoplite.sh/docs/cli#install", "https://hoplite.sh/docs/cli#upgrade", nil, "release"},
	"muse":     {"https://paseo.sh/docs/muse-code", "", nil, "release"},
}
var semver = regexp.MustCompile(`\b\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?`)
var claudeVersion = regexp.MustCompile(`(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)\s*\(Claude Code\)`)
var museBuild = regexp.MustCompile(`\(([^()]+)\)`)

func version(kind, output string) string {
	if kind == "claude" {
		match := claudeVersion.FindStringSubmatch(output)
		if len(match) > 1 {
			return match[1]
		}
		return ""
	}
	if kind == "muse" {
		match := museBuild.FindStringSubmatch(output)
		if len(match) > 1 {
			return match[1]
		}
	}
	return semver.FindString(strings.TrimSpace(output))
}
