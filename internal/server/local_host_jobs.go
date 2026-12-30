package server

import (
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon/awake"
	"github.com/ByteTrue/byspace/internal/home/backup"
)

type keepAwakeFunc func(context.Context, func() awake.Level, func() awake.State)
type periodicBackupFunc func(context.Context)

// StartLocalHostJobs runs the background jobs a local host owns and returns the function that
// stops them: holding sleep off while agents work, at the level the daemon's configuration names,
// and the periodic configuration backup.
//
// The executor reads the daemon's configuration, the one channel the web settings and the CLI
// write; nothing here keeps a setting of its own. The returned stop function cancels both owned
// workers and waits for them to exit, so the daemon does not leave sleep or backup work behind.
func (s *Server) StartLocalHostJobs() func() {
	s.restartRecovery.Do(s.startRestartRecovery)
	s.StartAgentQueues()
	s.startChangeWatches()
	startBackup := func(ctx context.Context) {
		backup.StartPeriodic(ctx, s.homeDir, s.store.ReadBackup)
	}
	if os.Getenv("BYSPACE_E2E") == "1" {
		startBackup = nil
	}
	return startLocalHostJobs(func() awake.Level {
		return awake.NormalizeLevel(ResolveKeepAwake(s.store.LoadDaemonConfig()["keepAwake"]))
	}, s.HasActiveAgentWork, awake.Keep, startBackup)
}

func startLocalHostJobs(
	level func() awake.Level,
	hasActiveWork func() bool,
	keepAwake keepAwakeFunc,
	startBackup periodicBackupFunc,
) func() {
	bgCtx, cancelBg := context.WithCancel(context.Background())
	var jobs sync.WaitGroup

	var busyMu sync.Mutex
	var lastBusy time.Time
	jobs.Add(1)
	go func() {
		defer jobs.Done()
		keepAwake(bgCtx, level, func() awake.State {
			if hasActiveWork != nil && hasActiveWork() {
				now := time.Now()
				busyMu.Lock()
				lastBusy = now
				busyMu.Unlock()
				return awake.State{Busy: true, Last: now}
			}
			busyMu.Lock()
			last := lastBusy
			busyMu.Unlock()
			return awake.State{Last: last}
		})
	}()

	if startBackup != nil {
		jobs.Add(1)
		go func() {
			defer jobs.Done()
			startBackup(bgCtx)
		}()
	}

	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			cancelBg()
			jobs.Wait()
		})
	}
}

// SetupDaemonLogFile sends the daemon's log lines to $BYSPACE_HOME/daemon.log and returns the
// file, or nil when nothing was attached.
//
// It attaches nothing when this process's standard error already is that log file: a daemon
// started in the background is spawned with both streams redirected there, and logging to it a
// second time would write every line twice.
func SetupDaemonLogFile(homeDir string) *os.File {
	if homeDir == "" {
		return nil
	}
	_ = os.MkdirAll(homeDir, 0o700)
	logPath := filepath.Join(homeDir, "daemon.log")
	if stderrIsLogFile(logPath) {
		return nil
	}
	if fi, err := os.Stat(logPath); err == nil && fi.Size() > 10<<20 {
		_ = os.Rename(logPath, logPath+".old")
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil
	}
	if runtime.GOOS == "windows" {
		log.SetOutput(f)
	} else {
		log.SetOutput(io.MultiWriter(os.Stderr, f))
	}
	return f
}

// stderrIsLogFile reports whether this process's standard error is already the log file.
func stderrIsLogFile(logPath string) bool {
	logInfo, err := os.Stat(logPath)
	if err != nil {
		return false
	}
	stderrInfo, err := os.Stderr.Stat()
	if err != nil {
		return false
	}
	return os.SameFile(logInfo, stderrInfo)
}
