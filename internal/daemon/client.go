package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ByteTrue/byspace/internal/config"
	"github.com/ByteTrue/byspace/internal/local"
	"github.com/ByteTrue/byspace/internal/web"
)

func call(ctx context.Context, home, action string) (result, error) {
	return exchange(ctx, request{Home: home, Action: action})
}

func Access(ctx context.Context, home string, message AccessRequest) (result, error) {
	data, err := exchange(ctx, request{Home: home, Action: "access", Access: message})
	if err != nil {
		return nil, err
	}
	if data != nil {
		data["offline"] = false
		return data, nil
	}
	// Only a confirmed absent endpoint reaches this path. A timeout or lost
	// reply must not replay a mutation. The same lock excludes every worker.
	if err := local.Prepare(home); err != nil {
		return nil, err
	}
	lock, err := local.Lock(home, "daemon.lock", false)
	if err != nil {
		return nil, errors.New("DAEMON_BUSY: local owner channel unavailable")
	}
	defer lock.Close()
	acl, err := openAccess(home)
	if err != nil {
		return nil, err
	}
	defer acl.db.Close()
	data = acl.owner(message)
	if message, ok := data["error"].(string); ok {
		return nil, errors.New(message)
	}
	data["offline"] = true
	// Match the owner socket's JSON field names and timestamp representation.
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	var reply result
	if err := json.Unmarshal(raw, &reply); err != nil {
		return nil, err
	}
	return reply, nil
}

func exchange(ctx context.Context, req request) (result, error) {
	c, err := local.Dial(ctx, req.Home)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
			return nil, nil
		}
		return nil, err
	}
	defer c.Close()
	if deadline, ok := ctx.Deadline(); ok {
		c.SetDeadline(deadline)
	}
	// One object per connection. On an unbuffered Windows pipe, Encode's
	// trailing newline can leave Write blocked after the peer reads the
	// closing brace and starts writing its reply.
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := c.Write(payload); err != nil {
		return nil, err
	}
	var data result
	if err := json.NewDecoder(c).Decode(&data); err != nil {
		return nil, err
	}
	if message, ok := data["error"].(string); ok {
		return nil, errors.New(message)
	}
	return data, nil
}

func Status(ctx context.Context, home string) (result, error) {
	d, configErr := config.Read(home)
	data, err := call(ctx, home, "status")
	if err != nil {
		return nil, err
	}
	if data == nil {
		data = result{"localDaemon": "stopped", "connectedDaemon": "not_probed", "pid": nil, "listen": nil}
	}
	if configErr == nil {
		data["configuredListen"] = d.Listen()
	} else {
		data["configurationError"] = configErr.Error()
		data["configuredListen"] = nil
	}
	data["home"] = home
	data["logPath"] = filepath.Join(home, "daemon.log")
	return data, nil
}

func Stop(ctx context.Context, home string, force bool) (result, error) {
	action := "stop"
	if force {
		action = "stop_force"
	}
	data, err := call(ctx, home, action)
	if err != nil {
		return nil, err
	}
	if data == nil {
		data = result{"action": "not_running", "pid": nil, "forced": false, "usedLifecycleRpc": false}
	}
	data["home"] = home
	return data, nil
}

func Start(ctx context.Context, home string) (result, error) {
	if err := local.Prepare(home); err != nil {
		return nil, err
	}
	lock, err := local.Lock(home, "start.lock", true)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	current, err := call(ctx, home, "status")
	if err != nil {
		return nil, err
	}
	if current != nil {
		return launchResult(home, current, "already_running"), nil
	}
	log, err := local.Open(home, "daemon.log")
	if err != nil {
		return nil, err
	}
	defer log.Close()
	if err = config.Ensure(home); err == nil {
		var live *config.Live
		live, err = config.Load(home, false)
		if err == nil && live.WebEnabled() {
			_, err = web.Handler()
		}
	}
	if err != nil {
		fmt.Fprintln(log, err)
		return nil, fmt.Errorf("DAEMON_START_FAILED: %w. Logs: %s", err, log.Name())
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "__supervise", home)
	cmd.Stdout, cmd.Stderr = log, log
	local.Detach(cmd)
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("DAEMON_NOT_READY: %w. Logs: %s", ctx.Err(), log.Name())
		case err := <-done:
			return nil, fmt.Errorf("DAEMON_START_FAILED: %v. Logs: %s", err, log.Name())
		case <-ticker.C:
			if status, err := call(ctx, home, "status"); err == nil && status != nil {
				if status["pid"] != float64(cmd.Process.Pid) {
					return launchResult(home, status, "already_running"), nil
				}
				return launchResult(home, status, "started"), nil
			}
		}
	}
}

func launchResult(home string, status result, action string) result {
	return result{"home": home, "action": action, "pid": status["pid"], "startedAt": status["startedAt"], "listen": status["listen"], "logPath": filepath.Join(home, "daemon.log")}
}

func Reload(ctx context.Context, home string, saved bool) (result, error) {
	data, err := call(ctx, home, "reload")
	if err != nil {
		if saved {
			return nil, fmt.Errorf("CONFIG_SAVED_RELOAD_FAILED: Saved; reload failed: %w", err)
		}
		return nil, err
	}
	if data == nil {
		if !saved {
			return nil, errors.New("DAEMON_NOT_RUNNING: daemon not running")
		}
		return result{"action": "saved", "applied": false, "message": "Saved; not applied to a running daemon", "nextCommand": fmt.Sprintf("byspace daemon start --home %q", home)}, nil
	}
	if saved {
		data["action"] = "saved"
	}
	return data, nil
}

func Restart(ctx context.Context, home string) (result, error) {
	data, err := call(ctx, home, "restart")
	if err != nil {
		return nil, fmt.Errorf("RESTART_NOT_CONFIRMED: %w", err)
	}
	if data == nil {
		return nil, errors.New("DAEMON_NOT_RUNNING: daemon not running")
	}
	return data, nil
}

// StopInstance verifies the captured identity within the supervisor's
// serialized control loop, including when a new instance won a restart race.
func StopInstance(ctx context.Context, home string, pid int, startedAt string) error {
	_, err := exchange(ctx, request{Home: home, Action: "desktop-stop", PID: pid, StartedAt: startedAt})
	return err
}

func RestartInstance(ctx context.Context, home string, pid int, startedAt string) error {
	data, err := exchange(ctx, request{Home: home, Action: "desktop-restart", PID: pid, StartedAt: startedAt})
	if err == nil && data == nil {
		return errors.New("DAEMON_NOT_RUNNING: daemon not running")
	}
	return err
}
