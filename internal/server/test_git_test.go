package server

import (
	"errors"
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
	testutil.Offline()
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
	// Re-executed fixtures already receive a test-owned environment. They
	// can be killed or call os.Exit, so only the parent owns cleanup.
	if testutil.HelperInvocation(
		"TestACPAccountUsagePeer",
		"TestACPControlPersistencePeer",
		"TestACPRecoveryDaemonPeer",
		"TestAllocatePortFromScriptHelper",
		"TestCatalogSelectedLauncherHelper",
		"TestCompoundModelIdentityPeer",
		"TestConfiguredACPHistoryPeer",
		"TestConfiguredOptionsPeer",
		"TestDeniedUsageFixture",
		"TestGooseConfigFixture",
		"TestHostNativeQuotaPeer",
		"TestHostUsageNativeFixture",
		"TestHostUsagePresetFixture",
		"TestMetadataPiHelper",
		"TestMusePromptAdmissionFixtureHelper",
		"TestNativeOMPControlPeer",
		"TestOMPInstallationProcess",
		"TestOMPModelIdentityPeer",
		"TestOpenCodeDaemonOwnerHelper",
		"TestProviderAvailabilityProcess",
		"TestProviderCatalogPiHelper",
		"TestProviderCredentialProcess",
		"TestProviderInstallationProcess",
		"TestProviderLaunchCapabilityFixtureProcess",
		"TestScopedPiProcess",
		"TestScopedUsageProcess",
		"TestStubFactoryPeer",
		"TestUnknownUsageFixture",
		"TestWorkspaceScriptChild",
		"TestWorkspaceServiceEnvironmentChild",
	) {
		os.Exit(m.Run())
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

func TestHostTunnelRefusesExternal(t *testing.T) {
	tunnel := hostSSHTunnel{endpoint: "192.0.2.1:99999"}
	if _, err := tunnel.dial(t.Context()); !errors.Is(err, testutil.ErrOffline) {
		t.Fatalf("tunnel bypassed offline boundary: %v", err)
	}

	stream := &networkTunnelStream{id: 1}
	session := networkTunnelSession{ctx: t.Context(), streams: map[uint32]*networkTunnelStream{1: stream}}
	if _, err := session.dialValidatedAddresses(stream, []resolvedTunnelAddress{{Address: "192.0.2.1"}}, 99999); !errors.Is(err, testutil.ErrOffline) {
		t.Fatalf("stream bypassed offline boundary: %v", err)
	}
}
