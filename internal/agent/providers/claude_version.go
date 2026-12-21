package providers

import (
	"context"
	"regexp"
	"strconv"
	"time"

	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/proc"
)

var claudeVersionPattern = regexp.MustCompile(`\b(\d+)\.(\d+)\.(\d+)\b`)

// ProbeClaudeCodeVersion reads the CLI version using the configured launch command and environment.
// An unknown version omits manifest entries that require a known newer CLI.
func ProbeClaudeCodeVersion(ctx context.Context, providerConfig map[string]any) string {
	cfg := LaunchConfig{Provider: "claude", ProviderConfig: providerConfig}
	_, command, argv, err := ProviderCommandForLaunch(cfg)
	if err != nil {
		return ""
	}
	return probeClaudeCodeVersion(ctx, command, argv[min(1, len(argv)):], "", launchEnvironment(cfg))
}

func probeClaudeCodeVersion(ctx context.Context, command string, args []string, cwd string, env []string) string {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	binary := execres.LookupEnv(command, env)
	if binary == "" {
		return ""
	}
	cmd := proc.CommandContext(probeCtx, binary, append(append([]string(nil), args...), "--version")...)
	cmd.Dir = cwd
	cmd.Env = execres.AppendStandardDirs(env)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	return claudeVersionPattern.FindString(string(output))
}

func claudeCodeVersionAtLeast(version, minimum string) bool {
	left := claudeVersionPattern.FindStringSubmatch(version)
	right := claudeVersionPattern.FindStringSubmatch(minimum)
	if len(left) != 4 || len(right) != 4 {
		return false
	}
	for index := 1; index <= 3; index++ {
		l, _ := strconv.Atoi(left[index])
		r, _ := strconv.Atoi(right[index])
		if l != r {
			return l > r
		}
	}
	return true
}
