//go:build linux || darwin

package main_test

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLateWorkerShutdown(t *testing.T) {
	for _, mode := range []string{"resume", "force"} {
		t.Run(mode, func(t *testing.T) {
			f := isolated(t)
			f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
			f.ok("start")
			info := f.ok("status")
			worker, err := os.FindProcess(int(info["workerPid"].(float64)))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { worker.Signal(syscall.SIGCONT); f.cmd("stop", "--force").Run() }()
			if err = worker.Signal(syscall.SIGSTOP); err != nil {
				t.Fatal(err)
			}
			if b, e := f.cmd("stop").CombinedOutput(); e == nil || !strings.Contains(string(b), "STOP_NOT_CONFIRMED") {
				t.Fatalf("expected unconfirmed shutdown: %s", b)
			}
			if got := f.ok("status"); got["localDaemon"] != "stopping" || got["workerPid"] != info["workerPid"] {
				t.Fatal(got)
			}
			if mode == "force" {
				if got := f.ok("stop", "--force"); got["forced"] != true {
					t.Fatal(got)
				}
			} else if err = worker.Signal(syscall.SIGCONT); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
				if got := f.ok("status"); got["localDaemon"] == "stopped" {
					return
				} else if got["workerPid"] != info["workerPid"] {
					t.Fatal("worker was replaced")
				}
			}
			t.Fatal("supervisor still running")
		})
	}
}
