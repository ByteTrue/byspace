// Package cli is byspace's unified entrypoint for the daemon server, embedded web UI,
// E2EE relay server, desktop tray host, and agent CLI commands.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/execres"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/gui"
	"github.com/ByteTrue/byspace/internal/gui/autostart"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/relay"
	"github.com/ByteTrue/byspace/internal/selfupdate"
	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/store"
)

// DefaultDevAddr is the address repository development listens on. It is not a fallback for
// the CLI: scripts/dev-daemon.mjs sets BYSPACE_LISTEN, and a packaged daemon must default to
// the production port or `daemon start` and `daemon status` disagree.
const DefaultDevAddr = "127.0.0.1:6778"

const usageText = `byspace — single-binary AI coding agent host, desktop & mobile app, web workbench, CLI & E2EE relay

  byspace [app|gui|tray]          start the desktop system tray and open the local web app
  byspace serve [--addr host:port] [--home <dir>] [--relay <ws-url>] [--web-dir <dir>]
                                  run the daemon, Pi agent host, and web UI (default 127.0.0.1:6777)
  byspace web [--addr host:port] [--lan] [--home <dir>] [--web-dir <dir>]
                                  serve the web workbench in a browser alongside the daemon
  byspace relay [--addr host:port] [--web-dir <dir>]
                                  run the high-performance E2EE WebSocket relay (default 0.0.0.0:8787)
  byspace healthcheck [--url http://host:port]
                                  exit 0 when /health answers (used by container health checks)
  byspace attach <agent-id>          stream a running agent's output
  byspace ls [--home <dir>] [--json|--yaml|-q]
                                  list agents from $BYSPACE_HOME
  byspace run [--addr host:port] [--cwd <dir>] [--model <m>] [--thinking <l>] [--wait] <prompt>
                                  launch a Pi agent turn on the daemon
  byspace logs [--addr host:port] <agent-id>
                                  print an agent's timeline transcript
  byspace wait [--addr host:port] [--timeout <ms>] <agent-id>
                                  wait for an agent's active turn to finish
  byspace schedule <create|list|update|delete|...> [options]
                                  start a new agent on a cadence (create needs --provider)
  byspace heartbeat <create|list|delete> [options]
                                  prompt the agent this runs in on a cadence
  byspace worktree <create|list|archive> [options]
                                  create, list and archive git worktree workspaces
  byspace chief <status|cron|heartbeat|dream|memory> ...
                                  manage Chief personal assistant, cron reminders, heartbeat, and memory
  byspace mcp-hub <serve|config>  serve the MCP Hub to an agent over stdio, or print its connect entry
  byspace pair [--home <dir>] [--relay <host:port>] [--app-url <url>]
                                  print a remote pairing offer URL (#offer=...)
  byspace status                  alias for "byspace daemon status"
  byspace reload                  alias for "byspace daemon reload"
  byspace restart                 alias for "byspace daemon restart"
  byspace daemon <status|start|stop|restart|reload|set-password|print-plist|print-unit>
                                  manage daemon lifecycle, config reload and service definitions
  byspace update [check]           ask the running daemon to install the newest BySpace release, or only report it
  byspace version                 print version
`

// Main dispatches command-line arguments and returns the process exit code.
func Main(version string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		if err := runDefaultNoArgs(version, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace:", err)
			return 1
		}
		return 0
	}

	cmd := args[0]
	rest := args[1:]

	if strings.HasPrefix(cmd, "byspace://") {
		if err := runGUI(version, true, cmd); err != nil {
			fmt.Fprintln(stderr, "byspace:", err)
			return 1
		}
		return 0
	}

	// A bare path opens that project, the way `code .` does. Checked before the switch so the
	// convenience applies to every invocation, and only for an existing directory so a typo
	// still reports "unknown command" rather than a confusing open failure.
	if !knownCommand(cmd) && isPathLikeArg(cmd) {
		if resolved, resolveErr := resolveExistingDirectory(cmd); resolveErr == nil {
			if err := runOpenCmd([]string{resolved}, stdout); err != nil {
				fmt.Fprintln(stderr, "byspace open:", err)
				return 1
			}
			return 0
		}
	}

	switch cmd {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usageText)
		return 0
	case "-v", "--version", "version":
		fmt.Fprintln(stdout, version)
		return 0
	case "app", "gui":
		link := ""
		if len(rest) > 0 {
			link = rest[0]
		}
		if err := runGUI(version, true, link); err != nil {
			fmt.Fprintf(stderr, "byspace %s: %v\n", cmd, err)
			return 1
		}
		return 0
	case "tray":
		if err := runGUI(version, false, ""); err != nil {
			fmt.Fprintln(stderr, "byspace tray:", err)
			return 1
		}
		return 0
	case "serve":
		if err := runServe(version, rest, stdout); err != nil {
			if !errors.Is(err, errRestartUnderSupervisor) {
				fmt.Fprintln(stderr, "byspace serve:", err)
			}
			return 1
		}
		return 0
	case "web":
		if err := runWeb(version, rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace web:", err)
			return 1
		}
		return 0
	case "relay":
		if err := runRelay(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace relay:", err)
			return 1
		}
		return 0
	case "healthcheck":
		if err := runHealthcheck(rest); err != nil {
			fmt.Fprintln(stderr, "byspace healthcheck:", err)
			return 1
		}
		return 0
	case "ls":
		if err := runList(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace ls:", err)
			return 1
		}
		return 0
	case "run":
		if err := runAgentPrompt(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace run:", err)
			return 1
		}
		return 0
	case "attach":
		if err := runAttach(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace attach:", err)
			return 1
		}
		return 0
	case "logs":
		if err := runLogs(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace logs:", err)
			return 1
		}
		return 0
	case "wait":
		if err := runWait(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace wait:", err)
			return 1
		}
		return 0
	case "daemon":
		if err := runDaemonCmd(version, rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace daemon:", err)
			return 1
		}
		return 0
	case "devices":
		if err := runDevicesCmd(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace devices:", err)
			return 1
		}
		return 0
	case "heartbeat", "schedule":
		if err := runHeartbeatCmd(cmd, rest, stdout); err != nil {
			fmt.Fprintf(stderr, "byspace %s: %v\n", cmd, err)
			return 1
		}
		return 0
	case "worktree":
		if err := runWorktreeCmd(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace worktree:", err)
			return 1
		}
		return 0
	case "pair":
		if err := runPairCmd(version, rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace pair:", err)
			return 1
		}
		return 0
	case "agent":
		if err := runAgentGroupCmd(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace agent:", err)
			return 1
		}
		return 0
	case "send":
		if err := runAgentSend(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace send:", err)
			return 1
		}
		return 0
	case "stop", "cancel":
		if err := runAgentStop(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace stop:", err)
			return 1
		}
		return 0
	case "archive":
		if err := runAgentArchive(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace archive:", err)
			return 1
		}
		return 0
	case "rm", "delete", "kill":
		if err := runAgentDelete(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace rm:", err)
			return 1
		}
		return 0
	case "inspect":
		if err := runAgentInspect(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace inspect:", err)
			return 1
		}
		return 0
	case "detach":
		if err := runAgentDetach(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace detach:", err)
			return 1
		}
		return 0
	case "update":
		if shouldDispatchAgentUpdate(rest) {
			if err := runAgentUpdate(rest, stdout); err != nil {
				fmt.Fprintln(stderr, "byspace update:", err)
				return 1
			}
			return 0
		}
		if err := runUpdateCmd(version, rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace update:", err)
			return 1
		}
		return 0
	case "mode":
		if err := runAgentUpdate(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace mode:", err)
			return 1
		}
		return 0
	case "import":
		if err := runAgentImport(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace import:", err)
			return 1
		}
		return 0
	// These three are top-level aliases for daemon subcommands, matching the node CLI. They exist
	// because they are the commands a person types without thinking about which object owns them.
	case "status":
		if err := runDaemonCmd(version, []string{"status"}, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace status:", err)
			return 1
		}
		return 0
	case "reload":
		// `byspace reload` re-reads the daemon's config.json, matching the node CLI. Reloading one
		// agent lives under `byspace agent reload <id>` — the two used to share this verb, and the
		// bare command silently refreshed an agent instead of the config the user had just edited.
		if err := runDaemonReload(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace reload:", err)
			return 1
		}
		return 0
	case "restart":
		if err := runDaemonCmd(version, append([]string{"restart"}, rest...), stdout); err != nil {
			fmt.Fprintln(stderr, "byspace restart:", err)
			return 1
		}
		return 0
	case "project":
		if err := runProjectGroupCmd(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace project:", err)
			return 1
		}
		return 0
	case "workspace":
		if err := runWorkspaceGroupCmd(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace workspace:", err)
			return 1
		}
		return 0
	case "terminal":
		if err := runTerminalGroupCmd(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace terminal:", err)
			return 1
		}
		return 0
	case "provider":
		if err := runProviderGroupCmd(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace provider:", err)
			return 1
		}
		return 0
	case "script":
		if err := runScriptGroupCmd(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace script:", err)
			return 1
		}
		return 0
	case "permit":
		if err := runPermitGroupCmd(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace permit:", err)
			return 1
		}
		return 0
	case "clone":
		if err := runCloneCmd(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace clone:", err)
			return 1
		}
		return 0
	case "open":
		if err := runOpenCmd(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace open:", err)
			return 1
		}
		return 0
	case "onboard":
		if err := runOnboard(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace onboard:", err)
			return 1
		}
		return 0
	case "hooks":
		if err := runHooks(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace hooks:", err)
			return 1
		}
		return 0
	case "mcp-hub":
		if err := runMCPHubCmd(version, rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace mcp-hub:", err)
			return 1
		}
		return 0
	case "chief":
		if err := runChiefCmd(rest, stdout); err != nil {
			fmt.Fprintln(stderr, "byspace chief:", err)
			return 1
		}
		return 0
	default:
		fmt.Fprintf(stderr, "byspace: unknown command %q\n\n%s", cmd, usageText)
		return 1
	}
}

func runServe(version string, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", "", "listen address (default "+defaultListenAddr()+")")
	homeDir := fs.String("home", "", "byspace home directory")
	relayURL := fs.String("relay", os.Getenv("BYSPACE_RELAY_URL"), "optional relay ws:// or wss:// endpoint")
	webDir := fs.String("web-dir", os.Getenv("BYSPACE_WEB_DIR"), "optional static web UI directory")
	// The flags the node daemon accepts. Each one changes what the daemon does; accepting it and
	// ignoring it would be worse than rejecting it, because the user believes it worked.
	noWebUI := fs.Bool("no-web-ui", false, "do not serve the bundled web UI")
	webUI := fs.Bool("web-ui", false, "serve the bundled web UI (the default)")
	relayUseTLS := fs.Bool("relay-use-tls", false, "use wss:// for the relay and pairing offers")
	if err := fs.Parse(args); err != nil {
		return err
	}
	addrExplicit := flagWasSet(fs, "addr")
	resolvedHome, err := home.Resolve(*homeDir)
	if err != nil {
		return err
	}
	// The settings page saves `daemon.listen`; honouring it here is what makes the LAN toggle
	// take effect after a restart. An explicit --addr or BYSPACE_LISTEN still outranks it.
	listenAddr := resolveServeListenAddr(*addr, resolvedHome)

	srv, err := server.New(server.Options{
		HomeDir: resolvedHome,
		Version: version,
		WebDir:  *webDir,
		// Agents learn the address the daemon actually binds as BYSPACE_HOST, which for a unix
		// socket or a wildcard bind is not what was passed on the command line.
		ListenAddr:   listenAddr,
		DisableWebUI: *noWebUI && !*webUI,
		RelayUseTLS:  *relayUseTLS,
	})
	if err != nil {
		return err
	}
	// The daemon owns the start-at-login preference; the registration itself stays in the
	// autostart executor, which the process serving the daemon installs.
	srv.SetStartAtLoginApplier(autostart.Set)
	stopJobs := gui.StartLocalHostJobs(resolvedHome, srv.HasActiveAgentWork)
	defer stopJobs()
	// The daemon ships the skills, so an installed copy can be stale after an update. This runs on
	// the real entry point, not in server.New: constructing a server must not write to the user's
	// skill homes (tests and the offline pairing command also construct one).
	srv.AutoUpdateInstalledSkills()
	// Hook installation has the same constraint: it writes to the real agent config homes.
	srv.SyncTerminalAgentHooks()
	// The daemon's own update cadence: the periodic check and the idle watcher that relaunches it
	// into an installed update. It reaches the release feed, so it starts here too.
	srv.StartUpdateWatcher()
	// Closed explicitly before a restart spawns its replacement, so the successor reads settled
	// agent and terminal state instead of racing this process's teardown. The deferred call covers
	// every other exit.
	srvClosed := false
	defer func() {
		if !srvClosed {
			_ = srv.Close()
		}
	}()

	// BYSPACE_LISTEN accepts tcp, unix socket and windows named pipe forms; see
	// daemon.ParseListenTarget for why sockets matter in restricted environments.
	myPID := os.Getpid()
	// Check the PID lock before binding the listener so running `byspace serve` when the desktop
	// app or a background daemon is already up reports the running PID clearly instead of a raw
	// EADDRINUSE socket error.
	if existing, ok := daemon.ReadPIDLock(srv.HomeDir()); ok && !daemon.IsStale(srv.HomeDir(), existing) && existing.PID != myPID {
		return fmt.Errorf("another byspace daemon is already running (pid %d, started %s)", existing.PID, existing.StartedAt)
	}
	listenTarget, err := daemon.ParseListenTarget(listenAddr)
	if err != nil {
		return err
	}
	ln, err := listenTarget.Listen()
	if err != nil {
		return err
	}
	boundAddr := listenTarget.Address()
	startupExe, _ := selfupdate.Executable()
	exeName := ""
	if startupExe != "" {
		exeName = filepath.Base(startupExe)
	} else if exe, exeErr := os.Executable(); exeErr == nil {
		exeName = filepath.Base(exe)
	}
	_ = daemon.WritePIDLock(srv.HomeDir(), daemon.PIDLockInfo{
		PID:     myPID,
		Listen:  &boundAddr,
		ExeName: exeName,
	})
	defer daemon.RemovePID(srv.HomeDir(), myPID)

	heartbeatStop := make(chan struct{})
	defer close(heartbeatStop)
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-heartbeatStop:
				return
			case <-ticker.C:
				daemon.TouchPIDLock(srv.HomeDir())
			}
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The relay's lifecycle is owned by the server so a settings change takes effect without a
	// restart (see internal/server/relay_runtime.go). A --relay flag is an explicit override: an
	// operator launching the daemon with an endpoint means it, whatever an old config holds.
	if strings.TrimSpace(*relayURL) != "" {
		srv.SetRelayOverride(*relayURL)
		srv.ApplyRelayConfig(ctx)
	}

	httpSrv := &http.Server{Handler: srv}
	shutdownHTTP := func() {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(sctx)
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- httpSrv.Serve(ln) }()

	fmt.Fprintf(stdout, "● byspace daemon (%s) listening on %s [serverId=%s]\n", version, listenTarget.Address(), srv.ServerID())

	// A client's restart/stop ask lands here: the server cannot restart itself, this process owns
	// it. Both asks end the process, and this select has to hold the main goroutine — closing the
	// listener returns Serve immediately, so a restart handled in a goroutine loses that race and
	// the process exits without a replacement.
	control := server.ControlRequest{}
	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	case control = <-srv.ControlRequests():
	}
	shutdownHTTP()
	if !control.Restart {
		return nil
	}
	// The pid lock has to go before the replacement starts, or it fails the pre-bind check and
	// exits into an empty port.
	daemon.RemovePID(srv.HomeDir(), myPID)
	srvClosed = true
	_ = srv.Close()
	if daemon.Supervised() {
		return errRestartUnderSupervisor
	}
	// A restart asked for from the app has to pick up a saved daemon.listen. The address resolved
	// at this process's own startup is baked into the command line (or was never there); unless the
	// user or the environment owns it, drop it so the replacement resolves the saved setting.
	restartArgs := args
	if !addrExplicit && strings.TrimSpace(os.Getenv("BYSPACE_LISTEN")) == "" {
		restartArgs = withoutFlag(args, "addr")
	}
	if _, spawnErr := daemon.StartBackgroundArgs(startupExe, srv.HomeDir(), restartArgs); spawnErr != nil {
		fmt.Fprintf(os.Stderr, "daemon restart: %v\n", spawnErr)
	}
	return nil
}

// errRestartUnderSupervisor ends a supervised `serve` so the service manager starts the replacement.
//
// Not a failure: both systemd's Restart=on-failure and launchd's KeepAlive/ SuccessfulExit=false
// restart on a non-zero exit and leave a clean exit alone, which is what makes `daemon stop` stick.
var errRestartUnderSupervisor = errors.New("restarting under the service manager")

func runWeb(version string, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	addr := fs.String("addr", "", "listen address (default "+defaultListenAddr()+")")
	lan := fs.Bool("lan", false, "expose on 0.0.0.0")
	homeDir := fs.String("home", "", "byspace home directory")
	webDir := fs.String("web-dir", os.Getenv("BYSPACE_WEB_DIR"), "static web UI directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	resolvedHome, err := home.Resolve(*homeDir)
	if err != nil {
		return err
	}

	listenAddr := resolveServeListenAddr(*addr, resolvedHome)
	if *lan {
		_, port, splitErr := net.SplitHostPort(listenAddr)
		if splitErr == nil {
			listenAddr = "0.0.0.0:" + port
		}
	}

	// If a daemon is already answering /health on this address, report its URL instead of failing on EADDRINUSE.
	if st, err := probeHealth(listenAddr); err == nil {
		fmt.Fprintf(stdout, "● byspace web already served on http://%s [serverId=%s]\n", listenAddr, st.ServerID)
		if os.Getenv("BYSPACE_E2E") != "1" {
			_ = gui.OpenLocalWebApp(gui.BuildLocalWebURL(daemon.DialAddress(listenAddr), ""))
		}
		return nil
	}

	if os.Getenv("BYSPACE_E2E") != "1" {
		go func() {
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := probeHealth(listenAddr); err == nil {
					_ = gui.OpenLocalWebApp(gui.BuildLocalWebURL(daemon.DialAddress(listenAddr), ""))
					return
				}
				time.Sleep(50 * time.Millisecond)
			}
		}()
	}

	return runServe(version, []string{"--addr", listenAddr, "--home", resolvedHome, "--web-dir", *webDir}, stdout)
}

func runRelay(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("relay", flag.ContinueOnError)
	addr := fs.String("addr", "0.0.0.0:8787", "relay listen address")
	webDir := fs.String("web-dir", os.Getenv("BYSPACE_WEB_DIR"), "optional static web UI directory")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := relay.NewServer(relay.Options{WebDir: *webDir})
	httpSrv := &http.Server{Handler: srv}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(sctx)
	}()

	fmt.Fprintf(stdout, "● byspace relay listening on http://%s\n", ln.Addr().String())
	err = httpSrv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func runHealthcheck(args []string) error {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	url := fs.String("url", "http://127.0.0.1:8080", "base URL serving /health")
	if err := fs.Parse(args); err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(strings.TrimRight(*url, "/") + "/health")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}

func runList(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	homeDir := fs.String("home", "", "byspace home directory")
	asJSON := fs.Bool("json", false, "output JSON")
	asYAML := fs.Bool("yaml", false, "output YAML")
	quiet := fs.Bool("q", false, "output ids only")
	fs.BoolVar(quiet, "quiet", false, "output ids only")
	includeArchived := fs.Bool("a", false, "include archived agents")
	fs.BoolVar(includeArchived, "all", false, "include archived agents")
	var unusedGlobal bool
	fs.BoolVar(&unusedGlobal, "g", false, "global")
	if err := fs.Parse(args); err != nil {
		return err
	}

	resolvedHome, err := home.Resolve(*homeDir)
	if err != nil {
		return err
	}
	st := store.New(resolvedHome)
	agents, err := st.ListAgents()
	if err != nil {
		return err
	}

	// Archived agents are hidden by default: the list is what the user is working on, and a
	// history of every finished agent makes it unreadable. -a brings them back.
	if !*includeArchived {
		visible := make([]store.AgentRecord, 0, len(agents))
		for _, a := range agents {
			if a.ArchivedAt == nil {
				visible = append(visible, a)
			}
		}
		agents = visible
	}

	switch resolveOutputMode(*asJSON, *asYAML, *quiet) {
	case ModeJSON:
		return writeJSON(stdout, agents)
	case ModeYAML:
		return writeYAML(stdout, toYAMLValue(agents))
	case ModeQuiet:
		ids := make([]string, 0, len(agents))
		for _, a := range agents {
			ids = append(ids, a.ID)
		}
		return writeQuiet(stdout, ids)
	}

	if len(agents) == 0 {
		fmt.Fprintln(stdout, "No agents found.")
		return nil
	}
	rows := make([][]string, 0, len(agents))
	for _, a := range agents {
		title := "(untitled)"
		if a.Title != nil && *a.Title != "" {
			title = *a.Title
		}
		rows = append(rows, []string{a.ID, a.Provider, a.LastStatus, title, a.Cwd})
	}
	return renderTable(stdout, []string{"ID", "PROVIDER", "STATUS", "TITLE", "CWD"}, rows)
}

func runAgentPrompt(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	cwd := fs.String("cwd", "", "working directory")
	model := fs.String("model", "", "model identifier")
	thinking := fs.String("thinking", "", "thinking level")
	wait := fs.Bool("wait", true, "wait for turn completion")
	// The node CLI spells "do not wait" as --detach / --background; --wait=false also works.
	detach := fs.Bool("detach", false, "start the agent and return immediately (implies --wait=false)")
	background := fs.Bool("background", false, "alias for --detach")
	fs.BoolVar(detach, "d", false, "alias for --detach / --background")
	// The rest of the flags the node CLI accepts. Without them `byspace run` could only start an
	// agent in the current directory with the default provider, so anything else needed the app.
	provider := fs.String("provider", "", "agent provider (default: the daemon's)")
	workspaceID := fs.String("workspace", "", "run inside an existing workspace")
	mode := fs.String("mode", "", "provider mode (see: byspace agent mode <id>)")
	title := fs.String("title", "", "agent title")
	waitTimeout := fs.Duration("wait-timeout", 0, "how long to wait when --wait is set")
	// --output-schema asks the daemon for a JSON object with these properties. It also changes what
	// run prints: the model's reply is the object, not prose, and printing prose (or the agent id)
	// makes the flag useless to a script.
	outputSchema := fs.String("output-schema", "", "JSON Schema the reply must satisfy (object or @file)")
	features := fs.String("features", "", "provider feature values as a JSON object, e.g. '{\"fast_mode\":true}'")
	// Worktree group. The three modes are what `create_agent_request.worktree` accepts; exposing
	// them here is what lets a CLI user get the same isolation the app's "new worktree" button
	// gives, instead of every agent sharing the main checkout.
	worktreeMode := fs.String("worktree-mode", "", "branch-off | checkout-branch | checkout-pr")
	worktreeSlug := fs.String("worktree-slug", "", "worktree directory name (default: derived from the branch)")
	newBranch := fs.String("new-branch", "", "branch to create (with --worktree-mode branch-off)")
	baseBranch := fs.String("base", "", "base ref for branch-off (default: the current HEAD)")
	branch := fs.String("branch", "", "existing branch (with --worktree-mode checkout-branch)")
	prNumber := fs.Int("pr-number", 0, "change request number (with --worktree-mode checkout-pr)")
	// --new-workspace is the node CLI's shorthand for "isolate this agent": local keeps the current
	// directory, worktree branches one. Exposed here because it is how the node CLI documents the
	// intent, while --worktree-mode spells out which branch.
	newWorkspace := fs.String("new-workspace", "", "local | worktree (shorthand for the isolation mode)")
	forge := fs.String("forge", "", "forge for a change-request checkout (default: detected)")
	imagePaths := multiFlag{}
	fs.Var(&imagePaths, "image", "image file to attach to the first message (repeatable)")
	var labels multiFlag
	fs.Var(&labels, "label", "key=value label (repeatable)")
	var envVars multiFlag
	fs.Var(&envVars, "env", "NAME=value for the agent process (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	prompt := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if prompt == "" {
		return errors.New("prompt is required")
	}
	if *detach || *background {
		*wait = false
	}
	workDir := *cwd
	if workDir == "" && strings.TrimSpace(*workspaceID) == "" {
		workDir, _ = os.Getwd()
	}

	// The context must outlive the wait, or a caller asking for a 30-minute timeout gets cancelled
	// after the default. Ten seconds of slack covers the create round trip.
	budget := time.Duration(waitBudget(*waitTimeout))*time.Millisecond + 10*time.Second
	if !*wait {
		budget = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	// Everything below validates flags before dialling. A typo in --worktree-mode or a non-image
	// passed as --image has to fail with its own message, not "connection refused" because the
	// daemon happened not to be running.
	cfg := map[string]any{}
	if p := strings.TrimSpace(*provider); p != "" {
		cfg["provider"] = p
	}
	if strings.TrimSpace(*workspaceID) == "" {
		cfg["cwd"] = workDir
	}
	if *model != "" {
		cfg["model"] = *model
	}
	if *thinking != "" {
		cfg["thinkingOptionId"] = *thinking
	}
	if *mode != "" {
		cfg["modeId"] = *mode
	}
	env, envErr := parseKeyValueFlags(envVars, "env")
	if envErr != nil {
		return envErr
	}
	if text := strings.TrimSpace(*features); text != "" {
		parsed := map[string]any{}
		if err := json.Unmarshal([]byte(text), &parsed); err != nil {
			return fmt.Errorf("--features is not a JSON object: %w", err)
		}
		cfg["featureValues"] = parsed
	}

	request := map[string]any{
		"type":          "create_agent_request",
		"requestId":     "cli_create",
		"initialPrompt": prompt,
		"config":        cfg,
	}
	// An agent running this command names itself as the caller, so the agent it starts is recorded
	// as its subagent. The daemon has no other way to know who asked: the CLI is one process
	// talking to one socket on behalf of whoever spawned it.
	if caller := strings.TrimSpace(os.Getenv("BYSPACE_AGENT_ID")); caller != "" {
		request["callerAgentId"] = caller
	}
	// env is a top-level field of create_agent_request, not part of config. The daemon stores it
	// with the agent and hands it to the provider process on every launch.
	if len(env) > 0 {
		request["env"] = env
	}
	if workspace := strings.TrimSpace(*workspaceID); workspace != "" {
		request["workspaceId"] = workspace
	}
	if *title != "" {
		request["title"] = *title
	}
	if parsed, labelErr := parseKeyValueFlags(labels, "label"); labelErr != nil {
		return labelErr
	} else if len(parsed) > 0 {
		request["labels"] = parsed
	}

	effectiveWorktreeMode := strings.TrimSpace(*worktreeMode)
	// --new-workspace worktree with no explicit mode means "branch off a new branch", which is what
	// the node CLI does; --new-workspace local cancels any worktree request.
	switch strings.TrimSpace(*newWorkspace) {
	case "local":
		effectiveWorktreeMode = ""
	case "worktree":
		if effectiveWorktreeMode == "" {
			effectiveWorktreeMode = "branch-off"
		}
	case "":
		// No opinion: --worktree-mode decides on its own.
	default:
		return fmt.Errorf("--new-workspace %q is not local or worktree", *newWorkspace)
	}

	if worktreeModeValue := effectiveWorktreeMode; worktreeModeValue != "" {
		worktree := map[string]any{"mode": worktreeModeValue}
		switch worktreeModeValue {
		case "branch-off":
			branchName := strings.TrimSpace(*newBranch)
			if branchName == "" && strings.TrimSpace(*newWorkspace) == "worktree" {
				// `--new-workspace worktree` alone means "isolate me"; the daemon names the branch
				// from the prompt, which is what the app does. Omitting newBranch is how that is
				// requested, so only an explicit --worktree-mode branch-off requires the name.
				worktree["mode"] = "branch-off"
			} else if branchName == "" {
				return errors.New("--worktree-mode branch-off needs --new-branch")
			} else {
				worktree["newBranch"] = branchName
			}
			if strings.TrimSpace(*baseBranch) != "" {
				worktree["base"] = strings.TrimSpace(*baseBranch)
			}
		case "checkout-branch":
			if strings.TrimSpace(*branch) == "" {
				return errors.New("--worktree-mode checkout-branch needs --branch")
			}
			worktree["branch"] = strings.TrimSpace(*branch)
		case "checkout-pr":
			if *prNumber <= 0 {
				return errors.New("--worktree-mode checkout-pr needs --pr-number")
			}
			worktree["prNumber"] = *prNumber
		default:
			// Named rather than ignored: a typo in the mode would otherwise create an agent in the
			// main checkout while the user believes they asked for isolation.
			return fmt.Errorf("--worktree-mode %q is not branch-off, checkout-branch or checkout-pr", worktreeModeValue)
		}
		if slug := strings.TrimSpace(*worktreeSlug); slug != "" {
			worktree["slug"] = slug
		}
		if strings.TrimSpace(*forge) != "" {
			worktree["forge"] = strings.TrimSpace(*forge)
		}
		request["worktree"] = worktree
	}

	if len(imagePaths) > 0 {
		images := make([]any, 0, len(imagePaths))
		for _, path := range imagePaths {
			data, mediaType, readErr := readImageForPrompt(path)
			if readErr != nil {
				return readErr
			}
			images = append(images, map[string]any{"data": data, "mimeType": mediaType})
		}
		request["images"] = images
	}

	if schemaText := strings.TrimSpace(*outputSchema); schemaText != "" {
		if strings.HasPrefix(schemaText, "@") {
			read, readErr := os.ReadFile(strings.TrimPrefix(schemaText, "@"))
			if readErr != nil {
				return readErr
			}
			schemaText = string(read)
		}
		var schema any
		if err := json.Unmarshal([]byte(schemaText), &schema); err != nil {
			return fmt.Errorf("--output-schema is not valid JSON: %w", err)
		}
		request["outputSchema"] = schema
	}

	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	if err := sendSessionReq(ctx, ws, request); err != nil {
		return err
	}

	created, err := waitSessionResp(ctx, ws, "status", "agent_created")
	if err != nil {
		return err
	}
	agentID, _ := created["agentId"].(string)
	if !*wait {
		fmt.Fprintln(stdout, agentID)
		return nil
	}

	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "wait_for_finish_request",
		"requestId": "cli_wait",
		"agentId":   agentID,
		"timeoutMs": waitBudget(*waitTimeout),
	}); err != nil {
		return err
	}
	waitResp, err := waitSessionResp(ctx, ws, "wait_for_finish_response", "")
	if err != nil {
		return err
	}
	// `lastMessage` carries the assistant's final text; `final` is the full agent snapshot
	// (protocol contract), so read the text from the dedicated field.
	if text, _ := waitResp["lastMessage"].(string); strings.TrimSpace(text) != "" {
		fmt.Fprintln(stdout, text)
		return nil
	}
	// A provider can finish without a recorded last message (the run was interrupted, or the turn
	// produced only tool calls). The timeline is the fallback the node CLI uses for the same case.
	if text := lastAssistantTextFromTimeline(ctx, ws, agentID); text != "" {
		fmt.Fprintln(stdout, text)
		return nil
	}
	fmt.Fprintln(stdout, agentID)
	return nil
}

// lastAssistantTextFromTimeline reads the newest assistant message from an agent's timeline.
//
// Needed because `wait_for_finish_response.lastMessage` can be empty while the transcript holds the
// answer. Printing the agent id instead is a silent failure: a script gets an opaque string and no
// way to tell it apart from a real reply.
func lastAssistantTextFromTimeline(ctx context.Context, ws *websocket.Conn, agentID string) string {
	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "fetch_agent_timeline_request",
		"requestId": "cli_timeline",
		"agentId":   agentID,
		"direction": "tail",
		"limit":     200,
	}); err != nil {
		return ""
	}
	resp, err := waitSessionResp(ctx, ws, "fetch_agent_timeline_response", "")
	if err != nil {
		return ""
	}
	entries, _ := resp["entries"].([]any)
	for index := len(entries) - 1; index >= 0; index-- {
		entry, ok := entries[index].(map[string]any)
		if !ok {
			continue
		}
		item, _ := entry["item"].(map[string]any)
		if item["type"] != "assistant_message" {
			continue
		}
		if text, _ := item["text"].(string); strings.TrimSpace(text) != "" {
			return text
		}
	}
	return ""
}

func runLogs(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	// The four flags the node CLI has. Without them `logs` could only dump everything once, which
	// is the least useful form: the common case is watching a running agent or looking at the tail
	// of a long one.
	follow := fs.Bool("f", false, "stream new entries as they arrive")
	fs.BoolVar(follow, "follow", false, "stream new entries as they arrive")
	tail := fs.Int("tail", 0, "show only the last N entries")
	since := fs.Duration("since", 0, "show entries from the last duration (e.g. 10m)")
	filter := fs.String("filter", "", "show only entries whose text contains this")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("agent-id is required")
	}
	agentID := fs.Arg(0)

	budget := 10 * time.Second
	if *follow {
		// A follow has no natural end. The deadline still exists so Ctrl-C is not the only exit:
		// an agent that never speaks again would otherwise leave the command waiting forever with
		// no way to tell whether it is still connected.
		budget = 24 * time.Hour
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "fetch_agent_timeline_request",
		"requestId": "cli_logs",
		"agentId":   agentID,
	}); err != nil {
		return err
	}

	resp, err := waitSessionResp(ctx, ws, "fetch_agent_timeline_response", "")
	if err != nil {
		return err
	}
	entries, _ := resp["entries"].([]any)

	if *since > 0 {
		entries = entriesSince(entries, time.Now().Add(-*since))
	}
	if *tail > 0 && len(entries) > *tail {
		entries = entries[len(entries)-*tail:]
	}
	needle := strings.ToLower(strings.TrimSpace(*filter))
	// The count is what a follower starts from: replaying everything again would duplicate the
	// history the caller just read.
	printed := 0
	var lastSeq int64
	for _, rawEntry := range entries {
		entry, ok := rawEntry.(map[string]any)
		if !ok {
			continue
		}
		if seq := entrySeq(entry); seq > lastSeq {
			lastSeq = seq
		}
		if needle != "" && !entryMatches(entry, needle) {
			continue
		}
		fmt.Fprintln(stdout, formatTimelineEntry(entry))
		printed++
	}

	if !*follow {
		return nil
	}
	// 0 means "from now"; the daemon decides what that is, so the cursor is the last seq we saw.
	return followTimeline(ctx, ws, agentID, lastSeq, needle, stdout)
}

// entriesSince keeps entries stamped at or after a cutoff.
func entriesSince(entries []any, cutoff time.Time) []any {
	kept := make([]any, 0, len(entries))
	for _, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		stamp, _ := entry["timestamp"].(string)
		parsed, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			// An entry with no readable timestamp is kept: dropping it silently would hide a
			// provider that stopped stamping, which is the more important problem.
			kept = append(kept, raw)
			continue
		}
		if !parsed.Before(cutoff) {
			kept = append(kept, raw)
		}
	}
	return kept
}

// entrySeq reads an entry's sequence number.
func entrySeq(entry map[string]any) int64 {
	switch value := entry["seq"].(type) {
	case float64:
		return int64(value)
	case int64:
		return value
	case int:
		return int64(value)
	}
	return 0
}

// entryMatches tests an entry against a lowercased needle.
func entryMatches(entry map[string]any, needle string) bool {
	return strings.Contains(strings.ToLower(formatTimelineEntry(entry)), needle)
}

// formatTimelineEntry renders one entry the way `logs` prints it.
func formatTimelineEntry(entry map[string]any) string {
	item, _ := entry["item"].(map[string]any)
	itemType, _ := item["type"].(string)
	text, _ := item["text"].(string)
	name, _ := item["name"].(string)
	if name != "" {
		return fmt.Sprintf("[%s:%s] %s", itemType, name, text)
	}
	return fmt.Sprintf("[%s] %s", itemType, text)
}

// followTimeline streams entries after cursor until the connection ends.
//
// Polls `fetch_agent_timeline_request` with `direction: "after"` rather than waiting on a push
// subscription: the request carries a cursor and the daemon answers with a delta, which needs no
// additional protocol surface on a CLI that only reads.
func followTimeline(ctx context.Context, ws *websocket.Conn, agentID string, cursor int64, needle string, stdout io.Writer) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}

		if err := sendSessionReq(ctx, ws, map[string]any{
			"type":        "fetch_agent_timeline_request",
			"requestId":   "cli_follow",
			"agentId":     agentID,
			"direction":   "after",
			"afterSeq":    cursor,
			"windowAfter": cursor,
		}); err != nil {
			return nil
		}
		resp, err := waitSessionResp(ctx, ws, "fetch_agent_timeline_response", "")
		if err != nil {
			return nil
		}
		entries, _ := resp["entries"].([]any)
		for _, rawEntry := range entries {
			entry, ok := rawEntry.(map[string]any)
			if !ok {
				continue
			}
			seq := entrySeq(entry)
			if seq <= cursor {
				continue
			}
			cursor = seq
			if needle != "" && !entryMatches(entry, needle) {
				continue
			}
			fmt.Fprintln(stdout, formatTimelineEntry(entry))
		}
	}
}

func runWait(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("wait", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	timeoutMs := fs.Int("timeout", 30000, "timeout in milliseconds")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("agent-id is required")
	}
	agentID := fs.Arg(0)

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*timeoutMs+5000)*time.Millisecond)
	defer cancel()

	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "wait_for_finish_request",
		"requestId": "cli_wait",
		"agentId":   agentID,
		"timeoutMs": *timeoutMs,
	}); err != nil {
		return err
	}
	resp, err := waitSessionResp(ctx, ws, "wait_for_finish_response", "")
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(resp, "", "  ")
	fmt.Fprintln(stdout, string(b))
	return nil
}

type healthStatus struct {
	Status   string `json:"status"`
	ServerID string `json:"serverId"`
	Version  string `json:"version"`
	// Relay is what the daemon is actually connected to. `daemon status` used to read config.json
	// for this, so a daemon started with `--relay` reported the configured address while dialling
	// somewhere else — a status command describing intent rather than runtime state.
	Relay *relayHealth `json:"relay"`
	// addr is the address that answered, which is not the address that was asked for when the
	// probe fell back to the one a PID lock recorded.
	addr string
}

// relayHealth is the relay section of /health.
type relayHealth struct {
	Enabled   bool   `json:"enabled"`
	Endpoint  string `json:"endpoint"`
	Connected string `json:"connected"`
	UseTLS    bool   `json:"useTls"`
}

// probeRecordedDaemon probes the address the CLI would talk to, then the one the daemon recorded.
//
// A daemon started with --addr is bound to that address alone, so probing only the default reports
// a running daemon as stopped. The PID lock it wrote is what the rest of the CLI already uses to
// find it, so status has to consult the same list instead of a single guess.
func probeRecordedDaemon(explicit, homeDir string) (*healthStatus, error) {
	var lastErr error
	for _, candidate := range daemonHostCandidatesForHome(explicit, homeDir) {
		st, err := probeHealth(candidate)
		if err == nil {
			st.addr = candidate
			return st, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no daemon address was available")
	}
	return nil, lastErr
}

// daemonBelongsToHome reports whether this home has a daemon of its own: a PID lock whose process
// is still alive. It is how `daemon status` tells its own daemon from one another home left running
// on the same port, which the health answer cannot say when it comes from an older build.
func daemonBelongsToHome(homeDir string) bool {
	lock, ok := daemon.ReadPIDLock(homeDir)
	if !ok || !daemon.ProcessAlive(lock.PID) {
		return false
	}
	return true
}

func probeHealth(addr string) (*healthStatus, error) {
	var lastErr error
	for _, path := range []string{"/health", "/api/health"} {
		st, err := probeHealthPath(addr, path)
		if err == nil {
			return st, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no health path answered")
	}
	return nil, lastErr
}

func probeHealthPath(addr, healthPath string) (*healthStatus, error) {
	u := addr
	transport := &http.Transport{Proxy: nil}
	// A unix socket has no URL to build; the health check has to go over the same connection the
	// rest of the client would use, or `daemon status` reports a running daemon as stopped.
	if socketPath, ok := unixSocketPath(addr); ok {
		u = "http://localhost"
		transport = &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var dialer net.Dialer
				return dialer.DialContext(ctx, "unix", socketPath)
			},
		}
	} else if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		// A wildcard bind is health-checked through loopback; 0.0.0.0 is not connectable on Windows.
		u = "http://" + daemon.DialAddress(addr)
	}
	client := &http.Client{Timeout: 2 * time.Second, Transport: transport}
	resp, err := client.Get(strings.TrimRight(u, "/") + healthPath)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	var st healthStatus
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return nil, err
	}
	return &st, nil
}

func runDaemonCmd(cliVersion string, args []string, stdout io.Writer) error {
	sub := "status"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}

	switch sub {
	case "reload":
		return runDaemonReload(rest, stdout)

	case "set-password":
		return runDaemonSetPassword(rest, stdinOrDefault(nil), stdout)

	case "status":
		fs := flag.NewFlagSet("daemon status", flag.ContinueOnError)
		addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
		homeDir := fs.String("home", "", "byspace home directory")
		if err := fs.Parse(rest); err != nil {
			return err
		}

		resolvedHome, err := home.Resolve(*homeDir)
		if err != nil {
			return err
		}
		srvID, _ := home.GetOrCreateServerID(resolvedHome)

		askExplicitly := strings.TrimSpace(*addr) != ""
		if st, healthErr := probeRecordedDaemon(*addr, resolvedHome); healthErr == nil &&
			(askExplicitly || daemonBelongsToHome(resolvedHome) || st.ServerID == srvID) {
			fmt.Fprintf(stdout, "running  addr=%s  serverId=%s  version=%s\n", st.addr, st.ServerID, st.Version)
			// A daemon that reports no serverId is not this build. Saying so is the difference between
			// "everything is configured" and "you are looking at the daemon the installer left behind".
			if st.ServerID == "" {
				fmt.Fprintf(stdout, "warning: that daemon reported no serverId, so it is not this build; stop it before starting this one\n")
			}
			// A version mismatch means the CLI and the daemon disagree about the protocol. The
			// symptom is a command that silently does nothing, so it is worth saying out loud
			// here rather than leaving the user to infer it from behaviour.
			if st.Version != "" && cliVersion != "" && st.Version != cliVersion {
				fmt.Fprintf(stdout, "warning: daemon runs %s but this CLI is %s; restart the daemon\n",
					st.Version, cliVersion)
			}
			reportUpdateStatus(stdout, st.addr)
			reportProviderHealth(stdout)
			reportRelayStatus(stdout, *homeDir, st.Relay)
			return nil
		}

		fmt.Fprintf(stdout, "stopped  home=%s  serverId=%s\n", resolvedHome, srvID)
		return nil

	case "start":
		fs := flag.NewFlagSet("daemon start", flag.ContinueOnError)
		addr := fs.String("addr", "", "daemon listen address (default "+defaultListenAddr()+")")
		homeDir := fs.String("home", "", "byspace home directory")
		relayURL := fs.String("relay", os.Getenv("BYSPACE_RELAY_URL"), "optional relay URL")
		relayUseTLS := fs.Bool("relay-use-tls", false, "use wss:// for the relay and pairing offers")
		noWebUI := fs.Bool("no-web-ui", false, "do not serve the bundled web UI")
		foreground := fs.Bool("foreground", false, "run in the foreground instead of daemonizing")
		webUI := fs.Bool("web-ui", false, "serve the bundled web UI (the default)")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		resolvedHome, err := home.Resolve(*homeDir)
		if err != nil {
			return err
		}
		addrExplicit := flagWasSet(fs, "addr")
		// Probe the address this daemon will actually use, which may be the home's saved
		// daemon.listen rather than the packaged default.
		listenAddr := resolveServeListenAddr(*addr, resolvedHome)
		if st, probeErr := probeHealth(listenAddr); probeErr == nil {
			srvID, _ := home.GetOrCreateServerID(resolvedHome)
			if st.ServerID == "" || st.ServerID != srvID {
				return fmt.Errorf("a daemon that is not this build is already listening on %s; stop it first", listenAddr)
			}
			fmt.Fprintf(stdout, "already running  addr=%s  serverId=%s\n", listenAddr, st.ServerID)
			return nil
		}
		// The home may already have a daemon on another address. Starting a second one for the same
		// home loses the bind race, and the pid lock can only describe one daemon, so report the
		// running one instead. Only the address that home recorded counts: a daemon on the default
		// port that belongs to a different home is a different daemon.
		if lock, ok := daemon.ReadPIDLock(resolvedHome); ok && lock.Listen != nil {
			recorded := strings.TrimSpace(*lock.Listen)
			if recorded != "" && recorded != listenAddr {
				recorded = daemonHostCandidatesForHome(recorded, resolvedHome)[0]
				if st, recErr := probeHealth(recorded); recErr == nil {
					fmt.Fprintf(stdout, "already running  addr=%s  serverId=%s\n", recorded, st.ServerID)
					fmt.Fprintf(stdout, "note: asked for %s; stop the daemon before changing its address\n", listenAddr)
					return nil
				}
			}
		}
		// The flags are forwarded to the serve process: accepting them here and not passing them on
		// would leave the user believing a setting took effect. --addr is the exception: a value
		// the user did not type must stay unresolved so the daemon reads the saved setting on each
		// start, including the restart a client asks for from the app.
		serveArgs := []string{"--home", resolvedHome}
		if addrExplicit {
			serveArgs = append(serveArgs, "--addr", *addr)
		}
		if strings.TrimSpace(*relayURL) != "" {
			serveArgs = append(serveArgs, "--relay", *relayURL)
		}
		if *relayUseTLS {
			serveArgs = append(serveArgs, "--relay-use-tls")
		}
		switch {
		case *noWebUI && !*webUI:
			serveArgs = append(serveArgs, "--no-web-ui")
		case *webUI && !*noWebUI:
			serveArgs = append(serveArgs, "--web-ui")
		}
		if *foreground {
			// Foreground means "the daemon is this process": no pid lock, no detach, logs on the
			// terminal. That is what a container entrypoint or a debugger needs, and it is why the
			// flag exists rather than being sugar for --web-ui.
			return runServe(cliVersion, serveArgs, stdout)
		}

		// Record how much log already exists: a failed start has to be diagnosed from what this
		// attempt wrote, not from the previous daemon's periodic metrics.
		logStart := daemonLogSize(resolvedHome)
		pid, err := daemon.StartBackgroundArgs("", resolvedHome, serveArgs)
		if err != nil {
			return err
		}
		// Wait for the daemon to actually serve before reporting success.
		//
		// Reporting "started" on a timeout is worse than reporting failure: the PID file exists
		// and the health check never answered, so the user believes the daemon is up and the
		// next command times out with no clue why. The most common cause is a port already in
		// use, which the child logs and exits from — so the log tail is the useful part of the
		// message.
		deadline := time.Now().Add(daemonStartTimeout)
		for time.Now().Before(deadline) {
			if st, healthErr := probeHealth(listenAddr); healthErr == nil {
				fmt.Fprintf(stdout, "started  pid=%d  addr=%s  serverId=%s\n", pid, listenAddr, st.ServerID)
				return nil
			}
			if !daemon.ProcessAlive(pid) {
				return fmt.Errorf("daemon exited during startup (pid %d); %s", pid, daemonLogTail(resolvedHome, logStart))
			}
			time.Sleep(50 * time.Millisecond)
		}
		return fmt.Errorf("daemon did not become ready within %s (pid %d); %s",
			daemonStartTimeout, pid, daemonLogTail(resolvedHome, logStart))

	case "stop":
		fs := flag.NewFlagSet("daemon stop", flag.ContinueOnError)
		// How long to wait after SIGKILL before giving up. A daemon finishing a large write can take
		// a moment to disappear, and "still running" on a process that is already dying is a
		// confusing thing to report.
		killTimeout := fs.Int("kill-timeout", 3, "seconds to wait after SIGKILL before failing")
		homeDir := fs.String("home", "", "byspace home directory")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		resolvedHome, err := home.Resolve(*homeDir)
		if err != nil {
			return err
		}
		// The flag is documented as "wait after SIGKILL", but the useful wait is before it: SIGTERM
		// is already the polite request, and SIGKILL cannot be waited on. The value is applied to
		// the SIGTERM grace period, which is the wait that actually decides the outcome.
		grace := time.Duration(*killTimeout) * time.Second
		if grace <= 0 {
			grace = 3 * time.Second
		}
		// The owner decides how the daemon stops; for the desktop app that is the app, not a `serve`
		// this CLI could signal.
		if controlAddr, pid := runningDaemonAddr("", resolvedHome); controlAddr != "" &&
			daemonControl(controlAddr, "requested by byspace daemon stop", false) &&
			awaitDaemonStop(controlAddr, 20*time.Second) {
			fmt.Fprintf(stdout, "stopped  pid=%d  home=%s\n", pid, resolvedHome)
			return nil
		}
		pid, stopped, err := daemon.StopRunningWithTimeout(resolvedHome, grace)
		if err != nil {
			return err
		}
		if stopped {
			fmt.Fprintf(stdout, "stopped  pid=%d  home=%s\n", pid, resolvedHome)
		} else {
			fmt.Fprintf(stdout, "not running  home=%s\n", resolvedHome)
		}
		return nil

	case "restart":
		fs := flag.NewFlagSet("daemon restart", flag.ContinueOnError)
		addr := fs.String("addr", "", "daemon listen address (default "+defaultListenAddr()+")")
		homeDir := fs.String("home", "", "byspace home directory")
		relayURL := fs.String("relay", os.Getenv("BYSPACE_RELAY_URL"), "optional relay URL")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		resolvedHome, err := home.Resolve(*homeDir)
		if err != nil {
			return err
		}
		// Ask the running daemon to restart itself before touching the process: only its owner can
		// bring it back on the same port, and the owner is not always a `serve` process.
		//
		// An unset --addr has to stay unset here, or the address the lock recorded is never probed
		// and a daemon on a non-default port looks absent.
		explicitAddr := ""
		if flagWasSet(fs, "addr") {
			explicitAddr = *addr
		}
		listenAddr := resolveServeListenAddr(*addr, resolvedHome)
		controlAddr, pidBefore := runningDaemonAddr(explicitAddr, resolvedHome)
		if controlAddr != "" && daemonControl(controlAddr, "requested by byspace daemon restart", true) {
			pid, restarted := awaitDaemonRestart(controlAddr, resolvedHome, pidBefore, 60*time.Second)
			if !restarted {
				return fmt.Errorf("the daemon accepted the restart but did not come back on %s; %s",
					controlAddr, daemonLogTail(resolvedHome, 0))
			}
			fmt.Fprintf(stdout, "restarted  pid=%d  addr=%s\n", pid, controlAddr)
			return nil
		}
		pid, stopped, err := daemon.StopRunning(resolvedHome)
		if err != nil {
			return err
		}
		// Wait for the port to be released before starting. Without this the new process can
		// lose the bind race against the one that is still shutting down, and `restart` reports
		// success while nothing is listening.
		daemon.WaitForShutdown(resolvedHome, listenAddr, 5*time.Second)
		// A daemon this CLI cannot signal is not a daemon it can restart: report that instead of
		// starting a second process that loses the bind race and reporting "already running".
		if !stopped {
			probeAddr := controlAddr
			if probeAddr == "" {
				probeAddr = listenAddr
			}
			if _, probeErr := probeHealth(probeAddr); probeErr == nil {
				return fmt.Errorf("the daemon on %s did not stop (pid %d); restart it from the app that hosts it",
					probeAddr, pid)
			}
		}
		startArgs := []string{"start", "--home", resolvedHome}
		if explicitAddr != "" {
			startArgs = append(startArgs, "--addr", explicitAddr)
		}
		if strings.TrimSpace(*relayURL) != "" {
			startArgs = append(startArgs, "--relay", *relayURL)
		}
		return runDaemonCmd(cliVersion, startArgs, stdout)

	case "install-service":
		fs := flag.NewFlagSet("daemon install-service", flag.ContinueOnError)
		homeDir := fs.String("home", "", "byspace home directory")
		addr := fs.String("addr", "", "daemon listen address (default "+defaultListenAddr()+")")
		fs.StringVar(addr, "listen", "", "daemon listen address (default "+defaultListenAddr()+")")
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		resolvedHome, resolveErr := home.Resolve(*homeDir)
		if resolveErr != nil {
			return resolveErr
		}
		exe, exeErr := os.Executable()
		if exeErr != nil {
			return exeErr
		}
		// Only an address the operator typed is baked into the unit. Otherwise the service would
		// pin the value from install time and the settings page's daemon.listen could never take
		// effect on the next start.
		serviceArgs := []string{"serve", "--home", resolvedHome}
		if flagWasSet(fs, "addr") || flagWasSet(fs, "listen") {
			serviceArgs = append(serviceArgs, "--addr", *addr)
		}
		result, installErr := daemon.InstallLoginService(
			exe,
			serviceArgs,
			daemon.CarriedEnviron(),
			daemon.LogPath(resolvedHome),
		)
		if installErr != nil {
			return installErr
		}
		if *asJSON {
			return writeJSON(stdout, map[string]any{
				"action":         "installed",
				"definitionPath": result.DefinitionPath,
				"loaded":         result.Loaded,
				"note":           result.Note,
			})
		}
		fmt.Fprintf(stdout, "definition: %s\n", result.DefinitionPath)
		if result.Loaded {
			fmt.Fprintln(stdout, "registered: yes — the daemon starts at login")
		} else {
			// The file exists but the platform did not accept it; saying "installed" would hide
			// the fact that nothing will start at login.
			fmt.Fprintln(stdout, "registered: no — the definition was written but not loaded")
			if result.Note != "" {
				fmt.Fprintf(stdout, "  %s\n", result.Note)
			}
			return fmt.Errorf("could not register the login service")
		}
		return nil

	case "uninstall-service":
		fs := flag.NewFlagSet("daemon uninstall-service", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if err := daemon.UninstallLoginService(); err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(stdout, map[string]any{"action": "uninstalled"})
		}
		fmt.Fprintln(stdout, "login service removed")
		return nil

	case "service-status":
		fs := flag.NewFlagSet("daemon service-status", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		status := daemon.QueryServiceStatus()
		if *asJSON {
			return writeJSON(stdout, map[string]any{
				"supported":  status.Supported,
				"registered": status.Registered,
				"running":    status.Running,
				"detail":     status.Detail,
			})
		}
		if !status.Supported {
			fmt.Fprintf(stdout, "login service: unsupported (%s)\n", status.Detail)
			return nil
		}
		switch {
		case !status.Registered:
			fmt.Fprintf(stdout, "login service: not installed (%s)\n", status.Detail)
		case status.Running:
			fmt.Fprintln(stdout, "login service: registered and running")
		default:
			fmt.Fprintf(stdout, "login service: registered but not running (%s)\n", status.Detail)
		}
		return nil

	case "print-plist":
		exe, _ := os.Executable()
		fmt.Fprint(stdout, daemon.RenderLaunchdPlist(exe, []string{"serve"}, daemon.CarriedEnviron(), ""))
		return nil

	case "print-unit":
		exe, _ := os.Executable()
		fmt.Fprint(stdout, daemon.RenderSystemdUnit(exe, []string{"serve"}, daemon.CarriedEnviron()))
		return nil

	default:
		return fmt.Errorf("unsupported daemon subcommand %q", sub)
	}
}

// defaultListenAddr is where a daemon started without --addr listens.
//
// It is the packaged port, not the development one. Returning the dev port made `daemon start`
// bind 6778 while every other command fell back to DefaultTCPListen, so a daemon that had just
// started looked stopped: `daemon start` wrote the PID file, probed 6778, timed out, and `byspace
// ls` then asked 6777 and reported nothing. Repository development sets BYSPACE_LISTEN (see
// scripts/dev-daemon.mjs), so the dev port does not need to be the fallback.
func defaultListenAddr() string {
	if v := strings.TrimSpace(os.Getenv("BYSPACE_LISTEN")); v != "" {
		return v
	}
	return DefaultTCPListen
}

// resolveServeListenAddr is the address a daemon serving this home should bind.
//
// An explicit --addr wins, then BYSPACE_LISTEN. Otherwise the home's saved daemon.listen is
// honoured: that is the value the settings page writes when LAN access is toggled, and reading it
// here is what makes the change take effect on the next start. The packaged default is the fallback.
func resolveServeListenAddr(flagValue, homeDir string) string {
	if v := strings.TrimSpace(flagValue); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("BYSPACE_LISTEN")); v != "" {
		return v
	}
	if homeDir != "" {
		if saved := store.New(homeDir).PersistedListenAddr(); saved != "" {
			return saved
		}
	}
	return defaultListenAddr()
}

// flagWasSet reports whether name was given on the command line rather than defaulted.
func flagWasSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}

// withoutFlag drops a value flag from a serve command line.
//
// Used when a client asks a `serve` daemon to restart: the address it bound was resolved from the
// saved setting, so carrying the resolved value into the replacement would freeze it. Both
// `-addr value` and `-addr=value` are accepted by the flag package.
func withoutFlag(args []string, name string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		trimmed := strings.TrimLeft(args[i], "-")
		switch {
		case trimmed == name:
			i++
		case strings.HasPrefix(trimmed, name+"="):
		default:
			out = append(out, args[i])
		}
	}
	return out
}

// dialDaemonWS connects to a daemon.
//
// When no explicit address was given, every recorded candidate is tried: a daemon may be listening
// on a unix socket or on TCP, and the CLI cannot know which without asking. Trying only one meant a
// command failed against a daemon that was plainly running.
func dialDaemonWS(ctx context.Context, addr string) (*websocket.Conn, error) {
	candidates := daemonHostCandidates(addr)
	if len(candidates) > 1 {
		failures := make([]string, 0, len(candidates))
		for _, candidate := range candidates {
			ws, err := dialDaemonWSAt(ctx, candidate)
			if err == nil {
				return ws, nil
			}
			failures = append(failures, candidate+": "+err.Error())
		}
		return nil, fmt.Errorf("no daemon reachable at %s", strings.Join(failures, "; "))
	}
	if len(candidates) == 1 {
		addr = candidates[0]
	}
	return dialDaemonWSAt(ctx, addr)
}

// dialDaemonWSAt connects to one address.
func cliTransportCredential(shared string) string {
	if credential := strings.TrimSpace(os.Getenv("BYSPACE_AGENT_CREDENTIAL")); credential != "" {
		return credential
	}
	return shared
}

func cliWSDialOptions(transport *http.Transport) *websocket.DialOptions {
	dialOptions := &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: transport},
	}
	// A launched agent uses its own credential; an ordinary human CLI uses the home credential.
	// BYSPACE_PASSWORD supports a CLI whose home credential file is not reachable.
	credential := ""
	if homeDir := homeDirForClientID(); homeDir != "" {
		credential = server.LoadCLICredential(homeDir)
	}
	if credential == "" {
		credential = strings.TrimSpace(os.Getenv("BYSPACE_PASSWORD"))
	}
	credential = cliTransportCredential(credential)
	if credential != "" {
		dialOptions.HTTPHeader = http.Header{"Authorization": []string{"Bearer " + credential}}
		// The daemon also accepts the bearer as a subprotocol for proxies that strip Authorization.
		dialOptions.Subprotocols = []string{"byspace.bearer." + credential}
	}
	return dialOptions
}

func dialDaemonWSAt(ctx context.Context, addr string) (*websocket.Conn, error) {
	// A unix socket address (an absolute path, or named pipe on Windows) has no host to dial.
	// The daemon supports listening on one for restricted environments, and without this every
	// command would fail to connect to a daemon that is plainly running.
	if socketPath, ok := unixSocketPath(addr); ok {
		return dialUnixSocket(ctx, socketPath)
	}

	wsURL := addr
	if !strings.HasPrefix(wsURL, "ws://") && !strings.HasPrefix(wsURL, "wss://") {
		wsURL = strings.TrimPrefix(wsURL, "http://")
		wsURL = strings.TrimPrefix(wsURL, "https://")
		// A wildcard bind is dialed through loopback; 0.0.0.0 is not a connectable address.
		wsURL = "ws://" + daemon.DialAddress(strings.TrimRight(wsURL, "/")) + "/ws"
	}
	// A daemon with a password rejects the upgrade outright, so a bearer has to ride on the handshake.
	dialOptions := cliWSDialOptions(&http.Transport{Proxy: nil})
	ws, _, err := websocket.Dial(ctx, wsURL, dialOptions)
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(64 * 1024 * 1024)

	hello := fmt.Sprintf(`{"type":"hello","clientId":%q,"protocolVersion":1}`, cliClientKey(homeDirForClientID()))
	if err := ws.Write(ctx, websocket.MessageText, []byte(hello)); err != nil {
		ws.CloseNow()
		return nil, err
	}
	info, err := waitSessionResp(ctx, ws, "status", "server_info")
	if err != nil {
		ws.CloseNow()
		return nil, err
	}
	rememberServerInfo(ws, info)
	return ws, nil
}

func sendSessionReq(ctx context.Context, ws *websocket.Conn, msg map[string]any) error {
	b, err := json.Marshal(map[string]any{
		"type":    "session",
		"message": msg,
	})
	if err != nil {
		return err
	}
	return ws.Write(ctx, websocket.MessageText, b)
}

func waitSessionResp(ctx context.Context, ws *websocket.Conn, wantType, wantStatus string) (map[string]any, error) {
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return nil, err
		}
		var env struct {
			Type    string `json:"type"`
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if err := json.Unmarshal(data, &env); err != nil || env.Type != "session" {
			continue
		}
		if env.Message.Type == "status" && env.Message.Payload["status"] == "agent_create_failed" {
			errMsg, _ := env.Message.Payload["error"].(string)
			return nil, errors.New(errMsg)
		}
		// A request the daemon refused answers with rpc_error instead of its response type. Waiting
		// for the response type then ran into the timeout and reported that instead of the reason.
		if env.Message.Type == "rpc_error" {
			errMsg, _ := env.Message.Payload["error"].(string)
			if strings.TrimSpace(errMsg) == "" {
				errMsg = "the daemon rejected the request"
			}
			return nil, errors.New(errMsg)
		}
		if env.Message.Type != wantType {
			continue
		}
		if wantStatus != "" {
			st, _ := env.Message.Payload["status"].(string)
			if st != wantStatus {
				continue
			}
		}
		return env.Message.Payload, nil
	}
}

// daemonStartTimeout bounds how long `daemon start` waits for the health check.
//
// Longer than the old 3s: a cold start that writes a fresh PID lock and opens a socket can take
// a moment on a loaded machine, and failing spuriously is its own kind of bug.
const daemonStartTimeout = 15 * time.Second

// daemonLogSize reports the current length of the daemon log, or 0 when it does not exist.
//
// `daemon start` records this before spawning so the timeout message can show only what this
// attempt wrote. The log is appended to across restarts, so its tail is usually the previous
// daemon's periodic metrics — which says nothing about why this start failed.
func daemonLogSize(homeDir string) int64 {
	info, err := os.Stat(daemon.LogPath(homeDir))
	if err != nil {
		return 0
	}
	return info.Size()
}

// daemonLogTail returns the last few lines of the daemon log, for an error message.
func daemonLogTail(homeDir string, since int64) string {
	file, err := os.Open(daemon.LogPath(homeDir))
	if err != nil {
		return "no daemon log yet"
	}
	defer file.Close()
	if since > 0 {
		if _, seekErr := file.Seek(since, io.SeekStart); seekErr != nil {
			return "daemon log is unreadable"
		}
	}
	raw, err := io.ReadAll(io.LimitReader(file, 256*1024))
	if err != nil {
		return "daemon log is unreadable"
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	eventLines := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.Contains(line, `"msg":"ws_runtime_metrics"`) {
			continue
		}
		eventLines = append(eventLines, line)
	}
	if len(eventLines) > 5 {
		eventLines = eventLines[len(eventLines)-5:]
	}
	tail := strings.TrimSpace(strings.Join(eventLines, "\n"))
	if tail == "" {
		if since > 0 {
			return "this start wrote nothing to the daemon log"
		}
		return "daemon log is empty"
	}
	return "last log lines:\n" + tail
}

// reportProviderHealth lists each built-in provider's binary and version.
//
// "(--version failed)" is the difference between "not installed" and "installed but broken",
// which need different fixes — and it is the state that used to be reported as simply missing.
func reportProviderHealth(stdout io.Writer) {
	fmt.Fprintln(stdout, "providers:")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for _, spec := range providers.BuiltinProviders {
		path := execres.Find(ctx, spec.Binary)
		if path == "" {
			fmt.Fprintf(stdout, "  %-16s %s (not found)\n", spec.ID, spec.Binary)
			continue
		}
		versionText, err := execres.Version(ctx, path)
		if err != nil || versionText == "" {
			fmt.Fprintf(stdout, "  %-16s %s (--version failed)\n", spec.ID, path)
			continue
		}
		fmt.Fprintf(stdout, "  %-16s %s (%s)\n", spec.ID, path, versionText)
	}
}

// unixSocketPath reports whether an address names a unix socket or named pipe.
//
// An absolute path is the socket form; a host:port always contains a colon before any separator,
// so the two cannot be confused.
func unixSocketPath(addr string) (string, bool) {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" || strings.Contains(trimmed, "://") {
		return "", false
	}
	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\\.\pipe\`) {
		return trimmed, true
	}
	// A relative path with a separator is a socket too; a bare "host:port" is not.
	if strings.ContainsRune(trimmed, '/') && !strings.ContainsRune(trimmed, ':') {
		return trimmed, true
	}
	return "", false
}

// dialUnixSocket opens a WebSocket over a unix socket.
func dialUnixSocket(ctx context.Context, socketPath string) (*websocket.Conn, error) {
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(dialCtx, "unix", socketPath)
		},
	}
	// The Host header is checked by the daemon's allowed-hosts rule; a socket connection has no
	// meaningful host, so it uses loopback, which the daemon always accepts.
	ws, _, err := websocket.Dial(ctx, "ws://localhost/ws", cliWSDialOptions(transport))
	if err != nil {
		return nil, fmt.Errorf("cannot connect to daemon socket %s: %w", socketPath, err)
	}
	ws.SetReadLimit(64 * 1024 * 1024)

	hello := fmt.Sprintf(`{"type":"hello","clientId":%q,"protocolVersion":1}`, cliClientKey(homeDirForClientID()))
	if err := ws.Write(ctx, websocket.MessageText, []byte(hello)); err != nil {
		ws.CloseNow()
		return nil, err
	}
	if _, err := waitSessionResp(ctx, ws, "status", "server_info"); err != nil {
		ws.CloseNow()
		return nil, err
	}
	return ws, nil
}
