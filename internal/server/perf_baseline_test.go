//go:build perfbaseline

package server

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var (
	perfDuration = flag.Duration("perf.duration", 0, "time under load after warm-up (0 = three rounds)")
	perfInterval = flag.Duration("perf.interval", 0, "pause between rounds")
	perfFiles    = flag.Int("perf.files", 10000, "tracked files")
	perfOutput   = flag.String("perf.output", "", "new JSONL file")
)

func perfEnvironment(t *testing.T) string {
	git, err := exec.LookPath("git")
	perfCheck(t, err)
	root := t.TempDir()
	t.Chdir(root)
	for _, pair := range os.Environ() {
		k, _, _ := strings.Cut(pair, "=")
		switch strings.ToUpper(k) {
		case "SYSTEMROOT", "WINDIR", "PATHEXT", "COMSPEC", "SYSTEMDRIVE", "GOMAXPROCS":
			continue
		}
		if k != "" {
			t.Setenv(k, "")
			perfCheck(t, os.Unsetenv(k))
		}
	}
	bin := filepath.Dir(git)
	if runtime.GOOS != "windows" {
		bin = filepath.Join(root, "bin")
		perfCheck(t, os.Mkdir(bin, 0700))
		perfCheck(t, os.Symlink(git, filepath.Join(bin, "git")))
	}
	t.Setenv("PATH", bin)
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TMP", "TEMP", "TMPDIR"} {
		t.Setenv(key, root)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	t.Setenv("BYSPACE_NODE_ENV", "development")
	home := filepath.Join(root, "fixture")
	t.Setenv("BYSPACE_HOME", home)
	return home
}

func TestPerformanceBaseline(t *testing.T) {
	if *perfOutput == "" {
		t.Skip("use scripts/perf-baseline.sh")
	}
	if *perfDuration < 0 || *perfDuration > 72*time.Hour || *perfInterval < 0 || *perfInterval > time.Hour || *perfFiles < perfDirty {
		t.Fatal("invalid duration, interval or file count")
	}
	file, err := os.OpenFile(*perfOutput, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	perfCheck(t, err)
	defer func() { perfCheck(t, file.Close()) }()
	log := json.NewEncoder(file)
	home := perfEnvironment(t)
	f := perfFixture{repo: perfRepo(t, *perfFiles)}
	s := newIsolatedTestServer(t, home)
	forbidProviderLaunch(t, s)
	f.server = s
	_, err = s.store.SaveDaemonConfigChecked(map[string]any{"idleRuntimeCleanup": false})
	perfCheck(t, err)
	f.sessions = perfSeed(t, s)
	f.rows = perfRows()
	setDaemonPassword(t, s, relayTestPassword)
	f.relay, f.url = newObservedRelay(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { f.relay.controlDone(s.ConnectRelay(ctx, f.url)) }()
	ready, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	perfCheck(t, f.relay.waitControlConnected(ready))
	perfCheck(t, log.Encode(map[string]any{
		"os": runtime.GOOS, "arch": runtime.GOARCH, "go": runtime.Version(),
		"files": *perfFiles, "dirty": perfDirty, "agents": perfAgents, "workspaces": perfWorkspaces,
		"timeline": perfTimeline, "duration": perfDuration.String(), "pause": perfInterval.String(),
	}))
	start := time.Now()
	for i := 0; ; i++ {
		m := f.round(t)
		runtime.GC()
		m["rssBytes"], m["handles"], m["children"] = perfOS(t)
		m["goroutines"] = int64(runtime.NumGoroutine())
		var memory runtime.MemStats
		runtime.ReadMemStats(&memory)
		m["heapBytes"] = int64(memory.HeapAlloc)
		m["round"] = int64(i)
		m["elapsedMs"] = time.Since(start).Milliseconds()
		perfCheck(t, log.Encode(m))
		if i == 0 {
			start = time.Now()
			continue
		}
		if (*perfDuration == 0 && i >= 3) || (*perfDuration > 0 && time.Since(start) >= *perfDuration) {
			break
		}
		pause := *perfInterval
		if *perfDuration > 0 {
			pause = min(pause, *perfDuration-time.Since(start))
		}
		time.Sleep(pause)
	}
	perfReport(t, file)
}
