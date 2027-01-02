package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/ByteTrue/byspace/internal/config"
	"github.com/ByteTrue/byspace/internal/web"
)

// ServeWorker serves the public listener. The supervisor owns the other end
// of the inherited pipes. Even a supervisor crash closes the input stream.
func ServeWorker(ctx context.Context, home string, in io.Reader, out io.Writer) error {
	dec := json.NewDecoder(in)
	var boot workerBoot
	if err := dec.Decode(&boot); err != nil {
		return err
	}
	deployment := boot.Deployment
	configureProxy()
	live, err := config.Load(home, deployment)
	if err != nil {
		return err
	}
	acl, err := openAccess(home)
	if err != nil {
		return err
	}
	defer acl.db.Close()
	if !deployment {
		acl.workerInstance = boot.Instance
	}
	acl.startAgents(ctx)
	providers, _ := live.Value("agents.providers")
	acl.sessions.instances = object(providers)
	defer acl.stopAgents()
	if err := acl.loadPassword(live, deployment); err != nil {
		return err
	}
	stopCheckpoint := make(chan struct{})
	defer close(stopCheckpoint)
	go acl.checkpoint(stopCheckpoint)
	addresses := live.Addresses()
	address := addresses[0]
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	defer listener.Close()
	mux := http.NewServeMux()
	if live.WebEnabled() {
		handler, err := web.Handler()
		if err != nil {
			return err
		}
		mux.Handle("/", handler)
	}
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result{"status": "ok", "timestamp": time.Now().UTC()})
	})
	if err := acl.identity(); err != nil {
		return err
	}
	// Sending previews outside this daemon requires host opt-in.
	if os.Getenv("BYSPACE_ENABLE_EXPO_PUSH") == "1" {
		stopPush := acl.startPush(ctx, "https://exp.host/--/api/v2/push/send")
		defer stopPush()
	}
	acl.restoreTerminals()
	relayCtx, stopRelay := context.WithCancel(ctx)
	defer stopRelay()
	acl.relay.ctx = relayCtx
	acl.relay.live = live
	acl.restoreToolCatalogs()
	acl.relay.listen = listener.Addr().String()
	mux.HandleFunc("/ws", acl.connect)
	mux.HandleFunc("GET /api/files/download", acl.downloadFile)
	mux.HandleFunc("GET /api/status", acl.status(listener.Addr().String()))
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Authentication required", http.StatusUnauthorized)
	})
	var policy atomic.Pointer[config.Policy]
	updatePolicy := func() {
		p := live.Policy()
		policy.Store(&p)
		acl.settings(live.ClientSettings())
		acl.configureUsage(live)
		acl.applyRelay(nil)
	}
	// Both supervisor and SDK reloads run under acl.mu. Only the worker
	// loop owns the listener map, so coalesce changes and read the latest
	// addresses there, outside any peer request.
	listenersChanged := make(chan struct{}, 1)
	acl.reloadConfig = func() (result, error) {
		data, err := live.Reload()
		if err != nil {
			return nil, err
		}
		if err = acl.loadPassword(live, false); err == nil {
			err = acl.loadMCP()
		}
		updatePolicy()
		select {
		case listenersChanged <- struct{}{}:
		default:
		}
		return data, err
	}
	updatePolicy()
	resume, _ := live.Value("agents.resumeOnStartup")
	text, ok := live.Value("agents.resumePrompt")
	if !ok {
		text = "Resume working."
	}
	if err := acl.recoverAgents(resume == true, str(text)); err != nil {
		return err
	}
	if err := acl.startSchedules(); err != nil {
		return err
	}
	acl.mu.Lock()
	err = acl.loadMCP()
	acl.mu.Unlock()
	if err != nil {
		return err
	}
	defer func() { acl.mu.Lock(); acl.mcp.stop(); acl.mu.Unlock() }()
	acl.startHostWatches()
	closeDesktop, err := acl.listenDesktop()
	if err != nil {
		return err
	}
	defer closeDesktop()
	srv := http.Server{Handler: protected(mux, &policy), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	extra := listeners{}
	extra.apply(addresses[1:], srv.Handler)
	defer extra.apply(nil, nil)
	retry := time.NewTicker(2 * time.Second)
	defer retry.Stop()
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(listener) }()
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if err := srv.Shutdown(stop); err != nil {
			srv.Close()
		}
	}()
	commands := make(chan request)
	done := make(chan struct{})
	defer close(done)
	go func() {
		defer close(commands)
		for {
			var command request
			if err := dec.Decode(&command); err != nil {
				return
			}
			select {
			case commands <- command:
			case <-done:
				return
			}
		}
	}()
	enc := json.NewEncoder(out)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-listenersChanged:
			acl.mu.Lock()
			addresses = live.Addresses()
			acl.mu.Unlock()
			extra.apply(addresses[1:], srv.Handler)
		case <-retry.C:
			extra.apply(addresses[1:], srv.Handler)
		case err := <-failed:
			return err
		case command, ok := <-commands:
			if !ok {
				return nil
			}
			var data result
			switch command.Action {
			case "terminal":
				acl.mu.Lock()
				data, err = acl.terminalCLI(command.Terminal)
				acl.mu.Unlock()
				if err != nil {
					data = result{"error": err.Error()}
				}
			case "access":
				if command.Access.Type == "usage.list_reports.request" {
					data = acl.ownerUsage(command.Access)
				} else {
					data = acl.owner(command.Access)
				}
				data["listen"] = listener.Addr().String()
			case "status":
				acl.mu.Lock()
				data = live.Settings()
				acl.mu.Unlock()
				data["extraListeners"] = extra.status(addresses[1:])
				data["workerPid"] = os.Getpid()
				data["listen"] = listener.Addr().String()
				data["localDaemon"] = "running"
				data["connectedDaemon"] = "reachable"

			case "reload":
				acl.mu.Lock()
				data, err = acl.reloadConfig()
				addresses = live.Addresses()
				acl.mu.Unlock()
				extra.apply(addresses[1:], srv.Handler)
				if err != nil {
					data = result{"error": err.Error()}
				}
			default:
				return errors.New("unknown supervisor command")
			}
			if err := enc.Encode(data); err != nil {
				return fmt.Errorf("reply to supervisor: %w", err)
			}
		}
	}
}
