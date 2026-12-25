package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/server"
)

// runDaemonReload re-reads config.json inside the running daemon.
//
// The daemon resolves most settings per use, so a reload is mostly about reporting: the command
// answers what took effect, what needs a restart, and what the environment is overriding. Its
// purpose is the third list — without it an edit that silently loses to BYSPACE_* looks applied.
func runDaemonReload(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("daemon reload", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "daemon.config.reload.request",
		"requestId": "cli_reload_1",
	}); err != nil {
		return err
	}
	payload, err := waitSessionResp(ctx, ws, "daemon.config.reload.response", "")
	if err != nil {
		return err
	}
	// A restart the reload scheduled runs at the daemon's next idle moment unless the user turned
	// idle auto-restart off. The command says which, so nobody is surprised by a restart.
	restartHint := func() string {
		const restartNow = "byspace restart restarts now"
		if err := sendSessionReq(ctx, ws, map[string]any{
			"type":      "get_daemon_config_request",
			"requestId": "cli_reload_config",
		}); err != nil {
			return restartNow
		}
		configPayload, configErr := waitSessionResp(ctx, ws, "get_daemon_config_response", "")
		if configErr != nil {
			return restartNow
		}
		config, _ := configPayload["config"].(map[string]any)
		stored, _ := config["update"].(map[string]any)
		if server.ResolveUpdatePreferences(stored).IdleAutoRestart {
			return "it runs at the next idle moment (" + restartNow + ")"
		}
		return "idle auto-restart is off, so run byspace restart to apply it"
	}

	printPathList(stdout, "applied", payload["appliedPaths"])
	printPathList(stdout, "restart required", payload["restartRequiredPaths"])
	if len(asStringSlice(payload["restartRequiredPaths"])) > 0 {
		fmt.Fprintf(stdout, "  restart pending — %s\n", restartHint())
	}
	printPathList(stdout, "overridden by the environment", payload["overrideControlledPaths"])
	var providerErrors []string
	if providerErr := providerValidationMessage(payload["providerConfigError"]); providerErr != "" {
		providerErrors = append(providerErrors, providerErr)
	}
	if providerErr := providerValidationMessage(payload["chiefProviderError"]); providerErr != "" {
		providerErrors = append(providerErrors, providerErr)
	}
	if len(providerErrors) > 0 {
		return errors.New(strings.Join(providerErrors, "\n"))
	}
	if len(asStringSlice(payload["appliedPaths"])) == 0 &&
		len(asStringSlice(payload["restartRequiredPaths"])) == 0 &&
		len(asStringSlice(payload["overrideControlledPaths"])) == 0 {
		fmt.Fprintln(stdout, "no changes")
	}
	return nil
}

func providerValidationMessage(raw any) string {
	failure, ok := raw.(map[string]any)
	if !ok {
		return ""
	}
	provider, _ := failure["provider"].(string)
	code, _ := failure["code"].(string)
	reason, _ := failure["reason"].(string)
	var message string
	switch code {
	case "invalid_provider_config":
		if provider == "" {
			message = fmt.Sprintf("providers: %s", reason)
		} else {
			message = fmt.Sprintf("Provider config %q is invalid: %s", provider, reason)
		}
	case "chief_provider_unavailable":
		message = reason
		if provider != "" {
			message = fmt.Sprintf("Chief provider %q is unavailable: %s", provider, reason)
		}
	case "chief_provider_unsupported":
		message = fmt.Sprintf("Chief provider %q is not supported: %s", provider, reason)
	default:
		message = reason
	}
	if retained, _ := failure["mainAgentRetained"].(bool); retained {
		message += "; the existing Main Agent remains on its current provider"
	}
	return message
}

// daemonControl asks the daemon on addr to restart or stop itself and reports whether it acked.
//
// The ask goes over the RPC instead of a signal because only the running executable can hand its
// replacement the listener: it knows how it was started and what has to wait for it.
// No ack means the daemon is unreachable, so the caller signals instead.
func daemonControl(addr, reason string, restart bool) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, addr)
	if err != nil {
		return false
	}
	defer ws.CloseNow()
	msgType, wantStatus := "shutdown_server_request", "shutdown_requested"
	if restart {
		msgType, wantStatus = "restart_server_request", "restart_requested"
	}
	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      msgType,
		"requestId": "cli_daemon_control_1",
		"reason":    reason,
	}); err != nil {
		return false
	}
	_, err = waitSessionResp(ctx, ws, "status", wantStatus)
	return err == nil
}

// runningDaemonAddr finds this home's daemon and returns the address that answers, plus the pid the
// lock records when it is alive.
//
// The serverId check is what keeps the command from signalling someone else's daemon: a daemon on
// the same port that reports a different home is not ours to stop, and an id that cannot be read is
// not proof either.
func runningDaemonAddr(explicit, homeDir string) (string, int) {
	st, err := probeRecordedDaemon(explicit, homeDir)
	if err != nil {
		return "", 0
	}
	srvID, err := home.GetOrCreateServerID(homeDir)
	if err != nil || srvID == "" || st.ServerID != srvID {
		return "", 0
	}
	pid, _ := daemon.ReadPID(homeDir)
	return st.addr, pid
}

// awaitDaemonStop waits until addr stops answering /health.
func awaitDaemonStop(addr string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := probeHealth(addr); err != nil {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// awaitDaemonRestart waits for a live daemon with a different pid than pidBefore to answer on addr.
//
// Health alone is not proof: the answer can come from the process that was asked to restart before
// it did anything, and the lock is briefly absent while it hands over. Only a live, different pid
// means the replacement is up.
func awaitDaemonRestart(addr, homeDir string, pidBefore int, timeout time.Duration) (int, bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := probeHealth(addr); err == nil {
			if pid, alive := daemon.ReadPID(homeDir); alive && pid != pidBefore {
				return pid, true
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return 0, false
}

// printPathList writes one indented line per changed setting, skipping empty lists so a reload that
// changed nothing stays quiet.
func printPathList(stdout io.Writer, label string, raw any) {
	paths := asStringSlice(raw)
	if len(paths) == 0 {
		return
	}
	fmt.Fprintf(stdout, "%s (%d)\n", label, len(paths))
	for _, path := range paths {
		fmt.Fprintf(stdout, "  %s\n", path)
	}
}

func asStringSlice(raw any) []string {
	switch typed := raw.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}

// runDaemonSetPassword sets the daemon password through the same RPC the settings page uses.
//
// Reading the password here rather than taking it as an argument keeps it out of the shell
// history and out of `ps`; the daemon hashes it, so the plaintext never reaches disk.
func runDaemonSetPassword(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("daemon set-password", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	clear := fs.Bool("clear", false, "remove the password instead of setting one")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var password string
	if *clear {
		password = ""
	} else {
		reader := bufio.NewReader(stdin)
		first, err := readPasswordLine(reader, "New daemon password: ", stdout)
		if err != nil {
			return err
		}
		if strings.TrimSpace(first) == "" {
			return errors.New("a password cannot be empty; use --clear to remove it")
		}
		second, err := readPasswordLine(reader, "Repeat password: ", stdout)
		if err != nil {
			return err
		}
		if first != second {
			return errors.New("the passwords do not match")
		}
		password = first
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	// nil clears; the daemon distinguishes "absent" from "explicitly null".
	var passwordValue any
	if !*clear {
		passwordValue = password
	}
	request := map[string]any{
		"type":      "daemon.auth.password.set.request",
		"requestId": "cli_setpw_1",
		"password":  passwordValue,
	}
	// A session authenticated by the local credential needs no current password. A remote CLI
	// carrying the shared password in the environment supplies it as the current password.
	if info := serverInfoFor(ws); info == nil || info["localCredentialAuth"] != true {
		if current := strings.TrimSpace(os.Getenv("BYSPACE_PASSWORD")); current != "" {
			request["currentPassword"] = current
		}
	}
	if err := sendSessionReq(ctx, ws, request); err != nil {
		return err
	}
	if _, err := waitSessionResp(ctx, ws, "daemon.auth.password.set.response", ""); err != nil {
		return err
	}
	if *clear {
		fmt.Fprintln(stdout, "password cleared")
		return nil
	}
	fmt.Fprintln(stdout, "password set")
	return nil
}

// readPasswordLine prompts and reads one line.
//
// Reading a line from stdin rather than the terminal is deliberate: a hidden prompt needs
// golang.org/x/term, and this command's job is to not put the password in argv, which a pipe
// satisfies just as well.
func readPasswordLine(reader *bufio.Reader, prompt string, stdout io.Writer) (string, error) {
	fmt.Fprint(stdout, prompt)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// stdinOrDefault lets the command be driven from a pipe in tests.
func stdinOrDefault(input io.Reader) io.Reader {
	if input != nil {
		return input
	}
	return os.Stdin
}
