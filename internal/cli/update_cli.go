package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/daemonapi"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/selfupdate"
	"github.com/ByteTrue/byspace/internal/server"
)

// shouldDispatchAgentUpdate reports whether `byspace update ...` was invoked with agent-update
// arguments (an agent ID or --model/--thinking flags) rather than the BySpace self-update.
func shouldDispatchAgentUpdate(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--proxy" || a == "--mirror" {
			i++
			continue
		}
		if strings.HasPrefix(a, "--proxy=") || strings.HasPrefix(a, "--mirror=") {
			continue
		}
		if a == "check" || a == "-h" || a == "--help" {
			return false
		}
		if strings.HasPrefix(a, "--model") || strings.HasPrefix(a, "--thinking") || strings.HasPrefix(a, "--addr") {
			return true
		}
		if !strings.HasPrefix(a, "-") {
			return true
		}
	}
	return false
}

const updateUsage = "usage: byspace update [check]"

// errUpdateHelp marks `byspace update --help`, which prints the usage and succeeds.
var errUpdateHelp = errors.New("help requested")

func parseUpdateArgs(args []string) (checkOnly bool, err error) {
	for _, arg := range args {
		switch {
		case arg == "check":
			checkOnly = true
		case arg == "-h" || arg == "--help":
			return false, errUpdateHelp
		case arg == "--proxy" || arg == "--mirror" || strings.HasPrefix(arg, "--proxy=") || strings.HasPrefix(arg, "--mirror="):
			return false, errors.New("byspace update takes no --proxy or --mirror: the process that runs the update reads BYSPACE_PROXY and BYSPACE_MIRROR")
		default:
			return false, fmt.Errorf("unexpected argument %q · %s", arg, updateUsage)
		}
	}
	return checkOnly, nil
}

// runUpdateCmd implements `byspace update [check]`. The command is a trigger: it asks the running
// daemon to look the release up and, for `update`, to install it, and renders what the daemon
// reports. With no daemon running, this process runs the same core itself.
func runUpdateCmd(version string, args []string, stdout io.Writer) error {
	checkOnly, err := parseUpdateArgs(args)
	if err != nil {
		if errors.Is(err, errUpdateHelp) {
			fmt.Fprintln(stdout, updateUsage)
			return nil
		}
		return err
	}
	homeDir, err := home.Resolve("")
	if err != nil {
		return err
	}
	if addr, _ := runningDaemonAddr("", homeDir); addr != "" {
		return runDaemonUpdateCmd(version, addr, checkOnly, stdout)
	}
	// A daemon that holds this home's lock owns the update even when it does not answer: replacing
	// this process's executable would update the wrong file and be a second update path.
	if lock, ok := daemon.ReadPIDLock(homeDir); ok && !daemon.IsStale(homeDir, lock) {
		return fmt.Errorf("a daemon holds this home's pid lock but does not answer; it may be restarting — try again, or stop it with `byspace daemon stop` first")
	}
	return runCoreUpdateCmd(version, checkOnly, stdout)
}

// reportExecutableMismatch says so when the executable this CLI runs from is not the one the
// daemon updates, and prints both paths and versions: only the daemon's executable is replaced,
// and there is no second update path for this one.
func reportExecutableMismatch(ctx context.Context, ws cliWS, cliVersion, daemonVersion string, stdout io.Writer) {
	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "daemon.get_status.request",
		"requestId": "cli_update_status",
	}); err != nil {
		return
	}
	payload, err := waitSessionResp(ctx, ws, "daemon.get_status.response", "")
	if err != nil {
		return
	}
	daemonPath, _ := payload["nodePath"].(string)
	cliPath, err := selfupdate.Executable()
	if err != nil || daemonPath == "" || sameExecutable(cliPath, daemonPath) {
		return
	}
	fmt.Fprintln(stdout, "note: this CLI is not the executable the daemon runs; only the daemon's is updated")
	fmt.Fprintf(stdout, "  this CLI    %s (%s)\n", cliPath, cliVersion)
	fmt.Fprintf(stdout, "  the daemon  %s (%s)\n", daemonPath, daemonVersion)
}

// sameExecutable reports whether two paths name the same file.
func sameExecutable(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if infoA, errA := os.Stat(a); errA == nil {
		if infoB, errB := os.Stat(b); errB == nil {
			return os.SameFile(infoA, infoB)
		}
	}
	cleanA, cleanB := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(cleanA, cleanB)
	}
	return cleanA == cleanB
}

// updateAnswer is what the daemon answered to a check or an install.
type updateAnswer struct {
	Installed bool               `json:"installed"`
	Refusal   string             `json:"refusal"`
	State     server.UpdateState `json:"state"`
}

// runDaemonUpdateCmd triggers the daemon's update and renders its progress and its answer.
func runDaemonUpdateCmd(version, addr string, checkOnly bool, stdout io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	daemonVersion := version
	if info := serverInfoFor(ws); info != nil {
		if reported, _ := info["version"].(string); reported != "" {
			daemonVersion = reported
		}
	}
	subject := fmt.Sprintf("the daemon at %s runs %s", addr, daemonVersion)
	fmt.Fprintf(stdout, "checking for a newer byspace (%s) …\n", subject)
	reportExecutableMismatch(ctx, ws, version, daemonVersion, stdout)

	requestType, responseType := "daemon.update.check.request", "daemon.update.check.response"
	if !checkOnly {
		requestType, responseType = "daemon.update.install.request", "daemon.update.install.response"
	}
	if err := sendSessionReq(ctx, ws, map[string]any{"type": requestType, "requestId": "cli_update_1"}); err != nil {
		return err
	}
	printer := &updateProgressPrinter{out: stdout}
	// The handshake is bounded separately from the reply.
	reply, report, stop := daemonapi.WaitForUpdate(context.Background(), printer.report)
	defer stop()
	payload, err := readUpdateAnswer(reply, ws, responseType, report)
	if err != nil {
		return err
	}
	answer, err := decodeUpdateAnswer(payload)
	if err != nil {
		return err
	}
	next := updateNextNothing
	if answer.Installed {
		installed := ""
		if answer.State.InstalledVersion != nil {
			installed = *answer.State.InstalledVersion
		}
		fmt.Fprintln(stdout, "  waiting for the daemon to restart into it …")
		next = awaitUpdateRestart(addr, installed, updateRestartWait)
	}
	return renderUpdateAnswer(stdout, checkOnly, subject, answer, next)
}

// updateRestartWait bounds how long the command waits for the daemon to come back on the version
// it just installed. A daemon with work in progress waits indefinitely, so the command reports
// that it is waiting rather than blocking for as long as the work takes.
var updateRestartWait = 30 * time.Second

// updateNext says what became of the process that ran the update.
type updateNext int

const (
	// updateNextNothing is the no-daemon path: nothing was running, so nothing restarts.
	updateNextNothing updateNext = iota
	// updateNextWaiting is a daemon that keeps serving the old image until nothing is busy.
	updateNextWaiting
	// updateNextRestarted is a daemon that came back on the version it installed.
	updateNextRestarted
	// updateNextGone is a daemon that stopped answering after the install.
	updateNextGone
)

// awaitUpdateRestart waits for addr to answer on version. A daemon that still answers on the old
// version is waiting for an idle moment; one that answers on the new version has restarted.
func awaitUpdateRestart(addr, version string, timeout time.Duration) updateNext {
	deadline := time.Now().Add(timeout)
	answered := false
	for time.Now().Before(deadline) {
		if st, err := probeHealth(addr); err == nil {
			if version != "" && st.Version == version {
				return updateNextRestarted
			}
			answered = true
		}
		time.Sleep(100 * time.Millisecond)
	}
	if answered {
		return updateNextWaiting
	}
	return updateNextGone
}

func decodeUpdateAnswer(payload map[string]any) (updateAnswer, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return updateAnswer{}, err
	}
	var answer updateAnswer
	if err := json.Unmarshal(raw, &answer); err != nil {
		return updateAnswer{}, err
	}
	return answer, nil
}

// readUpdateAnswer reads frames until the update response arrives, rendering the progress the
// daemon reports on the way.
func readUpdateAnswer(ctx context.Context, ws cliWS, responseType string, report func(server.UpdateProgress)) (map[string]any, error) {
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			if responseType == "daemon.update.install.response" {
				return nil, fmt.Errorf("lost the update response (%w) · run `byspace daemon status` to check the existing operation", err)
			}
			return nil, err
		}
		var env struct {
			Type    string `json:"type"`
			Message struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			} `json:"message"`
		}
		if err := json.Unmarshal(data, &env); err != nil || env.Type != "session" {
			continue
		}
		switch env.Message.Type {
		case "daemon.update.progress":
			var progress struct {
				Phase           string `json:"phase"`
				DownloadedBytes int64  `json:"downloadedBytes"`
				TotalBytes      int64  `json:"totalBytes"`
			}
			if json.Unmarshal(env.Message.Payload, &progress) == nil {
				report(server.UpdateProgress{
					Phase:           progress.Phase,
					DownloadedBytes: progress.DownloadedBytes,
					TotalBytes:      progress.TotalBytes,
				})
			}
		case "rpc_error":
			var refused struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(env.Message.Payload, &refused)
			if strings.TrimSpace(refused.Error) == "" {
				refused.Error = "the daemon rejected the request"
			}
			return nil, errors.New(refused.Error)
		case responseType:
			var payload map[string]any
			if err := json.Unmarshal(env.Message.Payload, &payload); err != nil {
				return nil, err
			}
			return payload, nil
		}
	}
}

// updateProgressPrinter renders a run in flight: one line per phase change and one per tenth of a
// download, so a long download never looks hung and a short one never floods the terminal.
type updateProgressPrinter struct {
	out       io.Writer
	phase     string
	bucket    int
	bytesLine bool
}

func (p *updateProgressPrinter) report(progress server.UpdateProgress) {
	switch progress.Phase {
	case server.UpdatePhaseDownloading:
		if progress.TotalBytes <= 0 {
			if p.phase != progress.Phase {
				p.phase = progress.Phase
				fmt.Fprintln(p.out, "  downloading …")
			}
			return
		}
		percent := int(progress.DownloadedBytes * 100 / progress.TotalBytes)
		if percent > 100 {
			percent = 100
		}
		bucket := percent / 10
		if p.bytesLine && p.phase == progress.Phase && bucket == p.bucket {
			return
		}
		p.phase, p.bucket, p.bytesLine = progress.Phase, bucket, true
		fmt.Fprintf(p.out, "  downloading %s / %s (%d%%)\n",
			humanBytes(progress.DownloadedBytes), humanBytes(progress.TotalBytes), percent)
	case server.UpdatePhaseInstalling:
		if p.phase != progress.Phase {
			p.phase = progress.Phase
			fmt.Fprintln(p.out, "  installing …")
		}
	}
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	suffixes := []string{"KB", "MB", "GB", "TB"}
	suffix := suffixes[0]
	for i := 1; i < len(suffixes) && value >= unit*unit; i++ {
		value /= unit
		suffix = suffixes[i]
	}
	return fmt.Sprintf("%.1f %s", value/unit, suffix)
}

// renderUpdateAnswer says what happened: what is available, what was installed, and what the
// process that runs it does next.
func renderUpdateAnswer(stdout io.Writer, checkOnly bool, subject string, answer updateAnswer, next updateNext) error {
	state := answer.State
	// A run that failed says so in the state it answers with, and the state is cleared at the
	// start of every run: an error here is this run's, never an old one's.
	if state.Error != nil && !answer.Installed {
		return errors.New(*state.Error)
	}
	installed := ""
	if state.InstalledVersion != nil {
		installed = *state.InstalledVersion
	}
	switch answer.Refusal {
	case server.UpdateRefusalNotNewer:
		if state.PendingRestart && installed != "" {
			fmt.Fprintf(stdout, "byspace %s is already installed and waiting for an idle moment · nothing was installed\n", installed)
			return nil
		}
		fmt.Fprintf(stdout, "✓ already up to date · byspace %s is the latest release · nothing was installed\n", state.CurrentVersion)
		return nil
	case server.UpdateRefusalNotReleaseBuild:
		return fmt.Errorf("byspace %s was built from source; install a release build to update it", state.CurrentVersion)
	case server.UpdateRefusalChecksumMissing:
		return errors.New("the newest release publishes no checksum; refusing to install an unverified download")
	case server.UpdateRefusalAlreadyUpdating:
		return errors.New("another update is already running; try again when it finishes")
	}
	if checkOnly {
		switch {
		case state.UpdateAvailable:
			fmt.Fprintf(stdout, "byspace %s is available (%s) · run `byspace update` to install it\n",
				*state.LatestVersion, subject)
		case state.PendingRestart && installed != "":
			fmt.Fprintf(stdout, "byspace %s is already installed and waiting for an idle moment · nothing was installed\n", installed)
		default:
			fmt.Fprintf(stdout, "✓ already up to date · byspace %s is the latest release · nothing was installed\n", state.CurrentVersion)
		}
		return nil
	}
	if !answer.Installed {
		if state.Error != nil {
			return errors.New(*state.Error)
		}
		return errors.New("the update installed nothing")
	}
	switch next {
	case updateNextRestarted:
		fmt.Fprintf(stdout, "✓ installed byspace %s and restarted the daemon into it\n", installed)
	case updateNextWaiting:
		fmt.Fprintf(stdout, "✓ installed byspace %s · waiting for an idle moment to restart (run `byspace restart` to restart now)\n", installed)
	case updateNextGone:
		fmt.Fprintf(stdout, "✓ installed byspace %s\n", installed)
		return errors.New("the daemon stopped answering after the install; check its log")
	default:
		fmt.Fprintf(stdout, "✓ installed byspace %s · nothing is running, so there is nothing to restart\n", installed)
	}
	return nil
}

// runCoreUpdateCmd is the no-daemon path: this process runs the daemon's update core itself.
// It installs the executable this process runs from, and there is nothing to restart.
func runCoreUpdateCmd(version string, checkOnly bool, stdout io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	subject := fmt.Sprintf("you have %s", version)
	fmt.Fprintf(stdout, "checking for a newer byspace (%s) · no daemon is running …\n", subject)

	printer := &updateProgressPrinter{out: stdout}
	core := server.NewUpdateCore(version, updateExecutable)
	outcome := core.Run(ctx, server.UpdateRun{Install: !checkOnly, Progress: printer.report})
	answer := updateAnswer{Installed: outcome.Installed, Refusal: outcome.Refusal, State: core.Snapshot()}
	return renderUpdateAnswer(stdout, checkOnly, subject, answer, updateNextNothing)
}

// updateExecutable resolves the executable an in-process install replaces: the one this process
// runs from. A test points it at a file of its own, so an install never replaces the test binary.
var updateExecutable = selfupdate.Executable

// reportUpdateStatus renders the update section of `daemon status`: what the daemon runs, what it
// has installed and is waiting to restart into, and the preferences it acts on. Both come from the
// daemon — its update state and its configuration — so the section never describes intent.
func reportUpdateStatus(stdout io.Writer, addr string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, addr)
	if err != nil {
		fmt.Fprintf(stdout, "update: unavailable (%v)\n", err)
		return
	}
	defer ws.CloseNow()

	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "daemon.update.get_state.request",
		"requestId": "cli_status_update",
	}); err != nil {
		fmt.Fprintf(stdout, "update: unavailable (%v)\n", err)
		return
	}
	payload, err := waitSessionResp(ctx, ws, "daemon.update.get_state.response", "")
	if err != nil {
		fmt.Fprintf(stdout, "update: unavailable (%v)\n", err)
		return
	}
	answer, err := decodeUpdateAnswer(payload)
	if err != nil {
		fmt.Fprintf(stdout, "update: unavailable (%v)\n", err)
		return
	}

	prefs := server.ResolveUpdatePreferences(nil)
	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "daemon.config.get.request",
		"requestId": "cli_status_config",
	}); err == nil {
		if configPayload, configErr := waitSessionResp(ctx, ws, "daemon.config.get.response", ""); configErr == nil {
			if config, ok := configPayload["config"].(map[string]any); ok {
				if stored, ok := config["update"].(map[string]any); ok {
					prefs = server.ResolveUpdatePreferences(stored)
				}
			}
		}
	}

	state := answer.State
	installed := "none"
	if state.InstalledVersion != nil {
		installed = *state.InstalledVersion
		if state.PendingRestart {
			installed += " · waiting for an idle moment"
		}
	}
	fmt.Fprintln(stdout, "update:")
	fmt.Fprintf(stdout, "  current version  %s\n", state.CurrentVersion)
	fmt.Fprintf(stdout, "  installed        %s\n", installed)
	fmt.Fprintf(stdout, "  pending restart  %s\n", yesNo(state.PendingRestart))
	if state.Phase != "" && state.Phase != server.UpdatePhaseIdle {
		fmt.Fprintf(stdout, "  in progress      %s", state.Phase)
		if state.Phase == server.UpdatePhaseDownloading && state.TotalBytes > 0 {
			fmt.Fprintf(stdout, " · %s / %s", humanBytes(state.DownloadedBytes), humanBytes(state.TotalBytes))
		}
		fmt.Fprintln(stdout)
	} else if state.Error != nil {
		fmt.Fprintf(stdout, "  last error       %s\n", *state.Error)
	}
	fmt.Fprintf(stdout, "  preferences      auto-check %s · auto-download %s · idle auto-restart %s · check every %s\n",
		onOff(prefs.AutoCheck), onOff(prefs.AutoDownload), onOff(prefs.IdleAutoRestart), updateIntervalText(prefs.CheckInterval))
}

func onOff(value bool) string {
	if value {
		return "on"
	}
	return "off"
}

func yesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

func updateIntervalText(interval time.Duration) string {
	if interval >= time.Hour && interval%time.Hour == 0 {
		hours := int(interval / time.Hour)
		if hours == 1 {
			return "1 hour"
		}
		return fmt.Sprintf("%d hours", hours)
	}
	minutes := int(interval.Minutes())
	if minutes == 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", minutes)
}
