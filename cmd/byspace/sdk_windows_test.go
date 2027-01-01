//go:build byspace_sdk

package main_test

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Build @byspace/client first. The regular Go tests have no Node dependency.
func TestWindowsSDKContract(t *testing.T) {
	f, addr := codexFixture(t)
	token := f.ok("access", "invite", "--add-device", "owner")["token"].(string)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "testdata/sdk.mjs", "ws://"+addr+"/ws", t.TempDir())
	cmd.Env = f.env
	cmd.Stdin = strings.NewReader(token)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("SDK contract: %v: %s", err, strings.ReplaceAll(string(output), token, "[test invite]"))
	}
}
