package providers

import (
	"context"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/proc"
)

var claudeVersionPattern = regexp.MustCompile(`\b(\d+)\.(\d+)\.(\d+)\b`)

// ProbeClaudeCodeVersion reads the installed CLI version using the configured launch command and
// environment. An unknown version omits manifest entries that require a known newer CLI.
func ProbeClaudeCodeVersion(ctx context.Context, providerConfig map[string]any) string {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	command := "claude"
	args := []string(nil)
	configured, err := configCommandArgv(providerConfig)
	if err != nil {
		return ""
	}
	if len(configured) > 0 {
		command = configured[0]
		args = append(args, configured[1:]...)
	}
	binary := execres.Find(probeCtx, command)
	if binary == "" {
		return ""
	}
	cmd := proc.CommandContext(probeCtx, binary, append(args, "--version")...)
	env := home.ExternalProcessEnv(os.Environ())
	if configuredEnv, ok := providerConfig["env"].(map[string]any); ok {
		for key, value := range configuredEnv {
			if text, ok := value.(string); ok {
				env = append(env, key+"="+text)
			}
		}
	}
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
