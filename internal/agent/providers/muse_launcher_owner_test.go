package providers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type quotaOwnerReadRPC struct {
	calls int
}

func (r *quotaOwnerReadRPC) Request(context.Context, string, any) (json.RawMessage, error) {
	r.calls++
	return json.RawMessage(`{"usage":{"tier":"Pro","observedAtMs":1700000000000,"window":{"usedPercent":25,"resetsAtMs":1700018000000,"windowDurationMins":300},"weekly":{"usedPercent":40,"resetsAtMs":1700604800000}}}`), nil
}

func (*quotaOwnerReadRPC) Close() error { return nil }

func TestMuseQuotaOwnerTracksLauncherMetadata(t *testing.T) {
	dir := t.TempDir()
	launcher := filepath.Join(dir, "muse-quota-launcher.cmd")
	if err := os.WriteFile(launcher, []byte("@exit /b 0\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := LaunchConfig{
		Provider:       "muse",
		Cwd:            dir,
		Env:            []string{"PATH=" + dir, "XDG_CONFIG_HOME=" + dir},
		ProviderConfig: map[string]any{"command": []any{launcher}},
	}
	_, _, argv, err := ProviderCommandForLaunch(cfg)
	if err != nil {
		t.Fatal(err)
	}
	owner := museQuotaOwner(cfg, launcher, argv[min(1, len(argv)):])
	rpc := &quotaOwnerReadRPC{}
	session := &MuseSession{quotaOwner: owner, quotaID: "quota-account", conn: rpc, status: "idle"}
	report, matched, err := session.ReadAccountUsage(t.Context(), cfg)
	if err != nil || !matched || rpc.calls != 1 || report.AccountID != "quota-account" || len(report.Windows) != 2 {
		t.Fatalf("matching owner report=%+v matched=%t err=%v calls=%d", report, matched, err, rpc.calls)
	}
	if err := os.WriteFile(launcher, []byte("@rem replaced launcher with different account implementation\r\n@exit /b 0\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, matched, err = session.ReadAccountUsage(t.Context(), cfg)
	if err != nil || matched || rpc.calls != 1 {
		t.Fatalf("replaced launcher read stale account: matched=%t err=%v calls=%d", matched, err, rpc.calls)
	}
}

func TestMuseQuotaOwnerTracksWrapperMetadata(t *testing.T) {
	dir := t.TempDir()
	launcher := filepath.Join(dir, "muse-interpreter.cmd")
	wrapper := filepath.Join(dir, "muse-wrapper.mjs")
	if err := os.WriteFile(launcher, []byte("@exit /b 0\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wrapper, []byte("// first wrapper\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := LaunchConfig{
		Provider:       "muse",
		Cwd:            dir,
		Env:            []string{"PATH=" + dir, "XDG_CONFIG_HOME=" + dir},
		ProviderConfig: map[string]any{"command": []any{launcher, wrapper}},
	}
	_, _, argv, err := ProviderCommandForLaunch(cfg)
	if err != nil {
		t.Fatal(err)
	}
	owner := museQuotaOwner(cfg, launcher, argv[min(1, len(argv)):])
	rpc := &quotaOwnerReadRPC{}
	session := &MuseSession{quotaOwner: owner, quotaID: "quota-account", conn: rpc, status: "idle"}
	if _, matched, err := session.ReadAccountUsage(t.Context(), cfg); err != nil || !matched || rpc.calls != 1 {
		t.Fatalf("matching wrapper matched=%t err=%v calls=%d", matched, err, rpc.calls)
	}
	if err := os.WriteFile(wrapper, []byte("// replacement wrapper with different account implementation\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, matched, err := session.ReadAccountUsage(t.Context(), cfg); err != nil || matched || rpc.calls != 1 {
		t.Fatalf("replaced wrapper read stale account: matched=%t err=%v calls=%d", matched, err, rpc.calls)
	}
}
