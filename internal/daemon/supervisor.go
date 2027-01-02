// Package daemon implements local lifecycle control. Only the supervisor
// starts and stops workers. CLI commands never send signals to recorded PIDs.
package daemon

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/local"
	"github.com/ByteTrue/byspace/internal/terminal"
)

type result = map[string]any
type workerBoot struct {
	Deployment  bool
	Instance    string
	Unconfirmed []result
}
type worker struct {
	instance string
	cmd      *exec.Cmd
	input    io.WriteCloser
	output   *json.Decoder
	done     chan error
}

func spawn(home string, deployment bool, unconfirmed []result) (*worker, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "__worker", home)
	cmd.Stderr = os.Stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	w := &worker{instance: rand.Text(), cmd: cmd, input: input, output: json.NewDecoder(output), done: make(chan error, 1)}
	go func() { w.done <- cmd.Wait(); close(w.done) }()
	if err = json.NewEncoder(input).Encode(workerBoot{Deployment: deployment, Instance: w.instance, Unconfirmed: unconfirmed}); err != nil {
		w.close()
		return nil, err
	}
	return w, nil
}

func (w *worker) close() {
	w.input.Close()
	select {
	case <-w.done:
	case <-time.After(5 * time.Second):
		w.cmd.Process.Kill() // Only the process handle returned by our own Start.
		<-w.done
	}
}

func (w *worker) call(command request) (result, error) {
	if err := json.NewEncoder(w.input).Encode(command); err != nil {
		return nil, err
	}
	var data result
	err := w.output.Decode(&data)
	return data, err
}

type request struct {
	WorkerInstance string
	KillTerminals  bool
	Terminal       *TerminalCommand
	PID            int
	StartedAt      string
	Home           string
	Action         string
	Access         AccessRequest
}

func serveOwner(ctx context.Context, ln net.Listener, clients chan<- net.Conn) {
	defer close(clients)
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		select {
		case clients <- c:
		case <-ctx.Done():
			c.Close()
			return
		}
	}
}

// Time spent running a command must not consume its reply deadline. A lost
// reply can leave the caller unsure whether a service was already started.
func replyToOwner(c net.Conn, data result) {
	c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	json.NewEncoder(c).Encode(data)
}

// Supervise keeps the installation lock across worker replacement. Control
// requests are serialized so a second client cannot interleave two launches.
func Supervise(ctx context.Context, home string, deployment bool, ready io.Writer) error {
	lock, err := local.Lock(home, "daemon.lock", false)
	if err != nil {
		return fmt.Errorf("supervisor lock: %w", err)
	}
	defer lock.Close()
	ln, err := local.Listen(home)
	if err != nil {
		return err
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	started := time.Now().UTC()
	idPath := filepath.Join(home, "server-id")
	id, err := os.ReadFile(idPath)
	if os.IsNotExist(err) {
		id = []byte(rand.Text())
		err = os.WriteFile(idPath, id, 0600)
	}
	if err != nil {
		return err
	}
	serverID := strings.TrimSpace(string(id))
	if serverID == "" {
		return errors.New("empty server-id")
	}
	var w *worker
	var unconfirmed []result
	launch := func() (result, error) {
		next, err := spawn(home, deployment, unconfirmed)
		if err != nil {
			return nil, err
		}
		status, err := next.call(request{Action: "status"})
		if err != nil {
			next.close()
			return nil, fmt.Errorf("daemon startup: %w", err)
		}
		w = next
		fmt.Fprintf(ready, "Listening on %s (PID %d)\n", status["listen"], os.Getpid())
		return status, nil
	}
	if _, err = launch(); err != nil {
		return err
	}
	defer func() { w.close() }()
	var lastCrash time.Time
	var stopping, cleanupTerminals bool
	finishStop := func() error {
		if cleanupTerminals {
			for _, h := range terminal.Discover(home) {
				if err := h.Stop(); err != nil {
					return err
				}
			}
		}
		return nil
	}
	clients := make(chan net.Conn)
	go serveOwner(ctx, ln, clients)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-w.done:
			if stopping {
				return finishStop()
			}
			if ctx.Err() != nil {
				return nil
			}
			if time.Since(lastCrash) < 10*time.Second {
				return errors.New("worker repeatedly exited; refusing a restart loop")
			}
			lastCrash = time.Now()
			fmt.Fprintln(ready, "Worker exited unexpectedly. Restarting.")
			if _, err = launch(); err != nil {
				return err
			}
		case c, ok := <-clients:
			if !ok {
				return errors.New("owner channel closed")
			}
			c.SetReadDeadline(time.Now().Add(10 * time.Second))
			var req request
			if err := json.NewDecoder(io.LimitReader(c, 4096)).Decode(&req); err != nil || req.Home != home {
				c.Close()
				continue
			}
			if req.Action == "worker-restart" {
				if deployment || req.PID != w.cmd.Process.Pid || req.WorkerInstance != w.instance {
					replyToOwner(c, result{"error": "DAEMON_CHANGED: worker ownership changed"})
					c.Close()
					continue
				}
				req.Action = "restart"
			}
			desktopStop := runtime.GOOS == "windows" && req.Action == "desktop-stop"
			if req.Action == "desktop-stop" || req.Action == "desktop-restart" {
				if req.PID != os.Getpid() || req.StartedAt != started.Format(time.RFC3339Nano) {
					replyToOwner(c, result{"error": "DAEMON_CHANGED: instance ownership changed"})
					c.Close()
					continue
				}
				req.Action = strings.TrimPrefix(req.Action, "desktop-")
			}
			var data result
			if stopping && req.Action != "stop" && req.Action != "stop_force" {
				if req.Action == "status" {
					replyToOwner(c, result{"localDaemon": "stopping", "connectedDaemon": "not_probed", "workerPid": w.cmd.Process.Pid, "serverId": serverID, "pid": os.Getpid(), "startedAt": started})
				} else {
					replyToOwner(c, result{"error": "DAEMON_STOPPING: worker is shutting down"})
				}
				c.Close()
				continue
			}
			switch req.Action {
			case "stop", "stop_force":
				cleanupTerminals = cleanupTerminals || desktopStop
				if !stopping {
					stopping = true
					w.input.Close()
				}
				forced := false
				select {
				case <-w.done:
				case <-time.After(5 * time.Second):
					if req.Action != "stop_force" {
						replyToOwner(c, result{"error": "STOP_NOT_CONFIRMED: worker still shutting down; use --force to permit cleanup"})
						c.Close()
						continue
					}
					forced = true
					w.cmd.Process.Kill()
					<-w.done
				}
				if err := finishStop(); err != nil {
					replyToOwner(c, result{"error": "STOP_NOT_CONFIRMED: terminal cleanup incomplete"})
					c.Close()
					return err
				}
				data = result{"action": "stopped", "forced": forced, "usedLifecycleRpc": true}
			case "restart":
				previous := w.cmd.Process.Pid
				w.close()
				unconfirmed = nil
				if req.KillTerminals {
					// No new terminals can start between workers. Only stop
					// workers discovered through this daemon's private sockets.
					for _, h := range terminal.Discover(home) {
						if err := h.Stop(); err != nil {
							cleanupTerminals = true
							unconfirmed = append(unconfirmed, result{"pid": h.WorkerPID, "role": "terminal", "reason": "stop_unconfirmed", "detail": "Terminal worker did not confirm exit"})
						}
					}
				}
				var launchErr error
				data, launchErr = launch()
				if launchErr != nil {
					replyToOwner(c, result{"error": "replacement worker did not become ready. See daemon.log"})
					c.Close()
					return launchErr
				}
				data["action"] = "restarted"
				data["previousWorkerPid"] = previous
				data["supervisorPid"] = os.Getpid()
				fmt.Fprintf(ready, "Restarted worker PID %d on %s\n", w.cmd.Process.Pid, data["listen"])
			case "status", "reload", "access", "terminal":
				data, err = w.call(req)
				if err != nil {
					// The worker may have crashed while the request was in flight. Do
					// not replay a mutation; let the lifecycle loop observe its exit.
					c.Close()
					w.close()
					continue
				}
			default:
				c.Close()
				continue
			}
			data["serverId"] = serverID
			data["pid"] = os.Getpid()
			data["startedAt"] = started
			replyToOwner(c, data)
			c.Close()
			if req.Action == "stop" || req.Action == "stop_force" {
				return nil
			}
		}
	}
}

// An acknowledgement from an old connection cannot restart a replacement worker.
func (a *access) restartLocalWorker(killTerminals bool) {
	a.mu.Lock()
	if a.restartPending {
		a.mu.Unlock()
		return
	}
	a.restartPending = true
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, _ = exchange(ctx, request{Home: a.home, Action: "worker-restart", KillTerminals: killTerminals, PID: os.Getpid(), WorkerInstance: a.workerInstance})
	a.mu.Lock()
	a.restartPending = false
	a.mu.Unlock()
}
