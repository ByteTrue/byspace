package server

import (
	"os"
	"os/exec"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil"
)

const (
	testGitAuthorName  = "BySpace Test"
	testGitAuthorEmail = "test@example.com"
)

// Git tests must not depend on the developer's global Git identity. Keep the
// package environment isolated the way CI is; shared test helpers opt in with
// an explicit fixture identity when they need to create commits.
func TestMain(m *testing.M) {
	if os.Getenv("BYSPACE_TUNNEL_CLI_HELPER") != "" {
		os.Exit(runFakeTunnelCLI())
	}
	if os.Getenv("BYSPACE_HOST_CLAUDE_QUOTA") == "1" {
		runHostClaudeQuotaPeer()
		return
	}
	if os.Getenv("BYSPACE_TEST_FAKE_SSH") == "1" {
		os.Exit(runFakeSSHHelper())
	}
	restoreEnv := testutil.IsolateProcessEnv()
	previousGlobal, hadGlobal := os.LookupEnv("GIT_CONFIG_GLOBAL")
	previousNoSystem, hadNoSystem := os.LookupEnv("GIT_CONFIG_NOSYSTEM")
	_ = os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	_ = os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	code := m.Run()
	restoreEnv()
	if hadGlobal {
		_ = os.Setenv("GIT_CONFIG_GLOBAL", previousGlobal)
	} else {
		_ = os.Unsetenv("GIT_CONFIG_GLOBAL")
	}
	if hadNoSystem {
		_ = os.Setenv("GIT_CONFIG_NOSYSTEM", previousNoSystem)
	} else {
		_ = os.Unsetenv("GIT_CONFIG_NOSYSTEM")
	}
	os.Exit(code)
}

func setTestGitIdentity(cmd *exec.Cmd) {
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME="+testGitAuthorName,
		"GIT_AUTHOR_EMAIL="+testGitAuthorEmail,
		"GIT_COMMITTER_NAME="+testGitAuthorName,
		"GIT_COMMITTER_EMAIL="+testGitAuthorEmail,
	)
}
