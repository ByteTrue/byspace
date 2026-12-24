package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"
)

const (
	tunnelProbeTimeout       = 5 * time.Second
	tunnelOutputDrainTimeout = 2 * time.Second
)

type cloudflaredTunnelProvider struct{}

func newCloudflaredTunnelProvider() tunnelExposureProvider { return &cloudflaredTunnelProvider{} }

func (p *cloudflaredTunnelProvider) ID() string          { return "cloudflared" }
func (p *cloudflaredTunnelProvider) PluginID() string    { return "builtin" }
func (p *cloudflaredTunnelProvider) Label() string       { return "Cloudflare Tunnel" }
func (p *cloudflaredTunnelProvider) Description() string { return "Free quick tunnel from Cloudflare" }
func (p *cloudflaredTunnelProvider) DocsURL() string {
	return "https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/"
}

func cloudflaredBinary() string {
	if value := strings.TrimSpace(os.Getenv("BYSPACE_CLOUDFLARED_PATH")); value != "" {
		return value
	}
	return "cloudflared"
}

func (p *cloudflaredTunnelProvider) Status(ctx context.Context) map[string]any {
	binary := cloudflaredBinary()
	probeCtx, cancel := context.WithTimeout(ctx, tunnelProbeTimeout)
	defer cancel()
	output, err := proc.CommandContext(probeCtx, binary, "--version").CombinedOutput()
	if err != nil {
		var execErr *exec.Error
		if errors.As(err, &execErr) || errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return map[string]any{
				"status":     "unavailable",
				"reason":     fmt.Sprintf("%s is not installed or not on PATH.", binary),
				"installUrl": "https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/",
				"fixHint":    "Install cloudflared and make sure it is on PATH, or set BYSPACE_CLOUDFLARED_PATH.",
			}
		}
		return map[string]any{
			"status":  "unavailable",
			"reason":  strings.TrimSpace(string(output)),
			"fixHint": "Run `" + binary + " --version` in a terminal to check the installation.",
		}
	}
	line := strings.TrimSpace(strings.Split(strings.TrimSpace(string(output)), "\n")[0])
	detail := "cloudflared (quick tunnel)"
	if line != "" {
		detail = line + " (quick tunnel)"
	}
	return map[string]any{"status": "available", "detail": detail}
}

var cloudflaredURLPattern = regexp.MustCompile(`(?i)https://[a-z0-9-]+\.trycloudflare\.com`)

func formatTunnelTargetURL(host string, port int) string {
	host = strings.TrimSpace(host)
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("http://%s:%d", host, port)
}

func (p *cloudflaredTunnelProvider) Open(ctx context.Context, _ string, target map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host, _ := target["host"].(string)
	port := anyInt(target["port"])
	if events.OnEvent != nil {
		events.OnEvent("connecting", "", "", "Starting cloudflared...", "")
	}
	binary := cloudflaredBinary()
	cmd := proc.Command(binary, "tunnel", "--no-autoupdate", "--url", formatTunnelTargetURL(host, port))
	handle, err := startTunnelCLIProcess(cmd, ctx, events, func(handle *tunnelCLIProcessHandle, line string) bool {
		match := cloudflaredURLPattern.FindString(line)
		if match == "" || strings.EqualFold(hostOfURL(match), "api.trycloudflare.com") {
			return false
		}
		handle.reportReady(match, "ephemeral", "")
		return true
	})
	if err != nil {
		return nil, fmt.Errorf("could not start cloudflared: %w", err)
	}
	return handle, nil
}

func hostOfURL(raw string) string {
	trimmed := strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	if idx := strings.IndexAny(trimmed, "/:"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	return trimmed
}

type tunnelCLIProcessHandle struct {
	cmd     *exec.Cmd
	reader  io.ReadCloser
	events  tunnelExposureProviderEvents
	context context.Context
	onLine  func(string) bool

	identity    string
	processDone chan struct{}
	settled     chan struct{}
	done        chan struct{}
	waitDone    chan struct{}
	watchDone   chan struct{}
	waitErr     error

	callbackMu sync.Mutex

	readerCloseOnce    sync.Once
	mu                 sync.Mutex
	stateCond          *sync.Cond
	ready              bool
	closing            bool
	closed             bool
	cleanupSucceeded   bool
	lastShutdownErr    error
	naturalShutdownErr error
	terminalSent       bool
	activeCloseCalls   int

	shutdownProcessTree func(pid int, done <-chan struct{}, identity string) error
	shutdownMu          sync.Mutex
	shutdownComplete    bool
	onShutdownSuccess   func()
}

// startTunnelCLIProcess owns the tunnel CLI's process group and identity so shutdown can target
// the whole tree without relying on a PID that may already have exited or been recycled.
func startTunnelCLIProcess(cmd *exec.Cmd, ctx context.Context, events tunnelExposureProviderEvents, onLine func(*tunnelCLIProcessHandle, string) bool) (*tunnelCLIProcessHandle, error) {
	return startTunnelCLIProcessWithShutdownHook(cmd, ctx, events, onLine, proc.ShutdownProcessTree, nil)
}

func startTunnelCLIProcessWithShutdown(cmd *exec.Cmd, ctx context.Context, events tunnelExposureProviderEvents, onLine func(*tunnelCLIProcessHandle, string) bool, shutdown func(pid int, done <-chan struct{}, identity string) error) (*tunnelCLIProcessHandle, error) {
	return startTunnelCLIProcessWithShutdownHook(cmd, ctx, events, onLine, shutdown, nil)
}

func startTunnelCLIProcessWithShutdownHook(cmd *exec.Cmd, ctx context.Context, events tunnelExposureProviderEvents, onLine func(*tunnelCLIProcessHandle, string) bool, shutdown func(pid int, done <-chan struct{}, identity string) error, onShutdownSuccess func()) (*tunnelCLIProcessHandle, error) {
	handle := &tunnelCLIProcessHandle{
		cmd:                 cmd,
		context:             ctx,
		events:              events,
		processDone:         make(chan struct{}),
		settled:             make(chan struct{}),
		done:                make(chan struct{}),
		waitDone:            make(chan struct{}),
		watchDone:           make(chan struct{}),
		shutdownProcessTree: shutdown,
		onShutdownSuccess:   onShutdownSuccess,
	}
	handle.onLine = func(line string) bool {
		if onLine == nil {
			return false
		}
		return onLine(handle, line)
	}
	cmd.SysProcAttr = proc.OwnProcessGroup(cmd.SysProcAttr)
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout = writer
	cmd.Stderr = writer
	if err := cmd.Start(); err != nil {
		_ = writer.Close()
		_ = reader.Close()
		return nil, err
	}
	_ = writer.Close()
	handle.reader = reader
	handle.identity = proc.CaptureProcessIdentity(cmd.Process.Pid)
	go handle.waitProcess()
	go handle.runScanner(reader)
	go handle.watchContext(ctx)
	return handle, nil
}

func (h *tunnelCLIProcessHandle) reportReady(url, stability, detail string) {
	h.callbackMu.Lock()
	defer h.callbackMu.Unlock()
	h.mu.Lock()
	if h.ready || h.closing || h.closed || h.terminalSent {
		h.mu.Unlock()
		return
	}
	h.ready = true
	h.mu.Unlock()
	if h.events.OnEvent != nil {
		h.events.OnEvent("ready", url, stability, detail, "")
	}
}

func (h *tunnelCLIProcessHandle) emitTerminal(closeFailed bool, message string) {
	h.callbackMu.Lock()
	defer h.callbackMu.Unlock()
	h.mu.Lock()
	if h.terminalSent {
		h.mu.Unlock()
		return
	}
	h.terminalSent = true
	h.mu.Unlock()
	if closeFailed {
		if h.events.OnCloseFailed != nil {
			h.events.OnCloseFailed(message)
		} else if h.events.OnClosed != nil {
			h.events.OnClosed(message)
		}
		return
	}
	if h.events.OnClosed != nil {
		h.events.OnClosed(message)
	}
}

func (h *tunnelCLIProcessHandle) watchContext(ctx context.Context) {
	if h.watchDone != nil {
		defer close(h.watchDone)
	}
	if ctx == nil {
		return
	}
	select {
	case <-ctx.Done():
		if err := h.close(); err != nil {
			h.reportCloseFailure(err)
		}
	case <-h.done:
	}
}

func (h *tunnelCLIProcessHandle) broadcastLocked() {
	if h.stateCond != nil {
		h.stateCond.Broadcast()
	}
}

func (h *tunnelCLIProcessHandle) stateCondLocked() *sync.Cond {
	if h.stateCond == nil {
		h.stateCond = sync.NewCond(&h.mu)
	}
	return h.stateCond
}

func (h *tunnelCLIProcessHandle) reportCloseFailure(err error) {
	h.mu.Lock()
	for h.activeCloseCalls > 0 && !h.cleanupSucceeded {
		h.stateCondLocked().Wait()
	}
	cleanupSucceeded := h.cleanupSucceeded
	lastErr := h.lastShutdownErr
	h.mu.Unlock()
	if cleanupSucceeded {
		return
	}
	if lastErr == nil {
		lastErr = err
	}
	h.emitTerminal(true, fmt.Sprintf("Tunnel context ended but its process tree could not be shut down: %v", lastErr))
}

// waitProcess keeps Wait independent of the output pipe so a descendant holding stdout open
// cannot hide the root's natural exit. Any surviving descendants are then shut down, and output
// left held open by an unrelated writer is drained for a bounded grace period before the reader
// is closed so the buffered tail is still delivered. The shutdown outcome is recorded before
// the scanner decides how to report the natural exit so a cleanup failure cannot be swallowed
// or followed by an ordinary close callback.
func (h *tunnelCLIProcessHandle) waitProcess() {
	if h.waitDone != nil {
		defer close(h.waitDone)
	}
	waitErr := h.cmd.Wait()
	h.mu.Lock()
	h.waitErr = waitErr
	h.mu.Unlock()
	close(h.processDone)
	shutdownErr := h.shutdownTree()
	h.mu.Lock()
	h.naturalShutdownErr = shutdownErr
	h.broadcastLocked()
	h.mu.Unlock()
	if h.settled != nil {
		close(h.settled)
	}
	timer := time.NewTimer(tunnelOutputDrainTimeout)
	defer timer.Stop()
	select {
	case <-h.done:
	case <-timer.C:
		h.closeReader()
	}
}

func (h *tunnelCLIProcessHandle) closeReader() {
	h.readerCloseOnce.Do(func() {
		if h.reader != nil {
			_ = h.reader.Close()
		}
	})
}

func (h *tunnelCLIProcessHandle) recordShutdownOutcome(err error) {
	h.mu.Lock()
	if err == nil {
		h.cleanupSucceeded = true
		h.lastShutdownErr = nil
	} else {
		h.lastShutdownErr = err
	}
	h.broadcastLocked()
	h.mu.Unlock()
}

func (h *tunnelCLIProcessHandle) shutdownTree() error {
	h.shutdownMu.Lock()
	defer h.shutdownMu.Unlock()
	if h.shutdownComplete {
		return nil
	}
	if h.cmd == nil || h.cmd.Process == nil {
		h.shutdownComplete = true
		h.recordShutdownOutcome(nil)
		if h.onShutdownSuccess != nil {
			h.onShutdownSuccess()
		}
		return nil
	}
	shutdown := h.shutdownProcessTree
	if shutdown == nil {
		shutdown = proc.ShutdownProcessTree
	}
	if err := shutdown(h.cmd.Process.Pid, h.processDone, h.identity); err != nil {
		h.recordShutdownOutcome(err)
		return err
	}
	h.shutdownComplete = true
	h.recordShutdownOutcome(nil)
	if h.onShutdownSuccess != nil {
		h.onShutdownSuccess()
	}
	return nil
}

func tunnelNaturalCleanupFailure(shutdownErr, waitErr error) string {
	message := fmt.Sprintf("Tunnel process exited but its process tree could not be shut down: %v", shutdownErr)
	if waitErr != nil {
		message = fmt.Sprintf("%s; tunnel process: %v", message, waitErr)
	}
	return message
}

func (h *tunnelCLIProcessHandle) runScanner(reader io.Reader) {
	defer close(h.done)
	defer h.closeReader()
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		h.mu.Lock()
		suppressed := h.closing || h.closed || h.terminalSent
		h.mu.Unlock()
		if suppressed {
			continue
		}
		if h.onLine != nil && h.onLine(scanner.Text()) {
			continue
		}
	}
	<-h.processDone
	if h.settled != nil {
		<-h.settled
	}
	// The terminal outcome belongs to the final shutdown result. Wait for any
	// in-flight close attempt (including a context-watcher retry) and, when a
	// canceled context owns cleanup, for its watcher to finish reporting before
	// choosing the one-shot terminal callback.
	waitedWatcher := false
	var (
		closed             bool
		cleanupSucceeded   bool
		closing            bool
		ready              bool
		waitErr            error
		shutdownErr        error
		naturalShutdownErr error
	)
	for {
		h.mu.Lock()
		if !waitedWatcher && h.context != nil && h.context.Err() != nil && h.watchDone != nil {
			watchDone := h.watchDone
			h.mu.Unlock()
			<-watchDone
			waitedWatcher = true
			continue
		}
		for h.activeCloseCalls > 0 {
			h.stateCondLocked().Wait()
		}
		if !waitedWatcher && h.context != nil && h.context.Err() != nil && h.watchDone != nil {
			watchDone := h.watchDone
			h.mu.Unlock()
			<-watchDone
			waitedWatcher = true
			continue
		}
		closed = h.closed
		cleanupSucceeded = h.cleanupSucceeded
		closing = h.closing
		ready = h.ready
		waitErr = h.waitErr
		shutdownErr = h.lastShutdownErr
		naturalShutdownErr = h.naturalShutdownErr
		h.mu.Unlock()
		break
	}
	if closed || cleanupSucceeded {
		if closing || closed {
			h.emitTerminal(false, "")
			return
		}
	}
	if shutdownErr == nil {
		shutdownErr = naturalShutdownErr
	}
	if closing {
		if shutdownErr != nil {
			h.emitTerminal(true, tunnelNaturalCleanupFailure(shutdownErr, waitErr))
			return
		}
		h.emitTerminal(false, "")
		return
	}
	if !cleanupSucceeded {
		if shutdownErr != nil {
			h.emitTerminal(true, tunnelNaturalCleanupFailure(shutdownErr, waitErr))
			return
		}
	}
	message := ""
	if waitErr != nil {
		message = waitErr.Error()
	}
	if !ready {
		if message == "" {
			message = "Tunnel process exited before reporting a URL"
		}
		h.emitTerminal(false, message)
		return
	}
	if message == "" {
		message = "Tunnel process exited"
	}
	h.emitTerminal(false, message)
}

// Close marks close intent and cleans up the process tree. It is safe to call
// reentrantly from an event callback because it does not wait on workers.
func (h *tunnelCLIProcessHandle) close() error {
	h.mu.Lock()
	h.closing = true
	h.activeCloseCalls++
	h.broadcastLocked()
	h.mu.Unlock()
	err := h.shutdownTree()
	h.mu.Lock()
	if err == nil {
		h.closed = true
	}
	h.activeCloseCalls--
	h.broadcastLocked()
	h.mu.Unlock()
	if err != nil {
		return err
	}
	h.closeReader()
	return nil
}

func (h *tunnelCLIProcessHandle) Close() error {
	return h.close()
}

// CloseAndWait is the manager shutdown barrier: after a successful process-tree
// cleanup it joins the scanner, process waiter and context watcher, including any
// event callback they are delivering.
func (h *tunnelCLIProcessHandle) CloseAndWait() error {
	if err := h.close(); err != nil {
		return err
	}
	if h.done != nil {
		<-h.done
	}
	if h.waitDone != nil {
		<-h.waitDone
	}
	if h.watchDone != nil {
		<-h.watchDone
	}
	return nil
}

// Tailscale Funnel

type tailscaleFunnelProvider struct{}

func newTailscaleFunnelProvider() tunnelExposureProvider { return &tailscaleFunnelProvider{} }

func (p *tailscaleFunnelProvider) ID() string          { return "tailscale-funnel" }
func (p *tailscaleFunnelProvider) PluginID() string    { return "builtin" }
func (p *tailscaleFunnelProvider) Label() string       { return "Tailscale Funnel" }
func (p *tailscaleFunnelProvider) Description() string { return "Public HTTPS URL on your tailnet" }
func (p *tailscaleFunnelProvider) DocsURL() string     { return "https://tailscale.com/kb/1223/funnel" }

func tailscaleBinary() string {
	if value := strings.TrimSpace(os.Getenv("BYSPACE_TAILSCALE_PATH")); value != "" {
		return value
	}
	return "tailscale"
}

type tailscaleStatusPayload struct {
	BackendState string `json:"BackendState"`
	Self         struct {
		DNSName      string         `json:"DNSName"`
		Capabilities any            `json:"Capabilities"`
		CapMap       map[string]any `json:"CapMap"`
	} `json:"Self"`
}

func tailscaleHasFunnelCapability(status tailscaleStatusPayload) bool {
	switch caps := status.Self.Capabilities.(type) {
	case []any:
		for _, capValue := range caps {
			if text, ok := capValue.(string); ok && strings.Contains(strings.ToLower(text), "funnel") {
				return true
			}
		}
	case []string:
		for _, text := range caps {
			if strings.Contains(strings.ToLower(text), "funnel") {
				return true
			}
		}
	}
	for key, value := range status.Self.CapMap {
		if strings.Contains(strings.ToLower(key), "funnel") && value != nil && value != false {
			return true
		}
	}
	return false
}

func probeTailscaleFunnel(ctx context.Context, binary string) (map[string]any, string, error) {
	probeCtx, cancel := context.WithTimeout(ctx, tunnelProbeTimeout)
	defer cancel()
	output, err := proc.CommandContext(probeCtx, binary, "status", "--json").CombinedOutput()
	if err != nil {
		var execErr *exec.Error
		if errors.As(err, &execErr) || errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return map[string]any{
				"status":     "unavailable",
				"reason":     fmt.Sprintf("%s is not installed or not on PATH.", binary),
				"installUrl": "https://tailscale.com/download",
				"fixHint":    "Install Tailscale and sign in, or set BYSPACE_TAILSCALE_PATH.",
			}, "", err
		}
		return map[string]any{
			"status":  "unavailable",
			"reason":  "Tailscale is not running on this host.",
			"fixHint": "Run `tailscale up` and sign in to your tailnet.",
		}, "", err
	}
	var status tailscaleStatusPayload
	if err := json.Unmarshal(output, &status); err != nil {
		return map[string]any{
			"status": "unavailable", "reason": "Could not read Tailscale status.",
			"fixHint": "Run `tailscale status --json` in a terminal to check Tailscale.",
		}, "", err
	}
	switch {
	case !strings.EqualFold(status.BackendState, "Running"):
		return map[string]any{
			"status":  "unavailable",
			"reason":  "Tailscale is not connected on this host.",
			"fixHint": "Sign in to Tailscale and make sure the tailnet is running.",
		}, "", fmt.Errorf("Tailscale is not running")
	case strings.TrimSpace(status.Self.DNSName) == "":
		return map[string]any{
			"status":  "unavailable",
			"reason":  "Tailscale MagicDNS is not enabled for this host.",
			"fixHint": "Enable MagicDNS in the Tailscale admin console.",
		}, "", fmt.Errorf("Tailscale MagicDNS is unavailable")
	case !tailscaleHasFunnelCapability(status):
		return map[string]any{
			"status": "unavailable", "reason": "Tailscale Funnel is not enabled for this host.",
			"installUrl": "https://tailscale.com/kb/1223/funnel",
			"fixHint":    "Enable Funnel in the Tailscale admin console and run `tailscale funnel` once.",
		}, "", fmt.Errorf("Tailscale Funnel is not enabled")
	}
	dnsName := strings.TrimSuffix(strings.TrimSpace(status.Self.DNSName), ".")
	return map[string]any{"status": "available", "detail": dnsName}, dnsName, nil
}

func (p *tailscaleFunnelProvider) Status(ctx context.Context) map[string]any {
	status, _, _ := probeTailscaleFunnel(ctx, tailscaleBinary())
	return status
}

var tailscaleFunnelPorts = []int{443, 8443, 10000}
var tailscalePortMu sync.Mutex
var tailscaleReservedPorts = map[int]string{}

func occupiedTailscaleFunnelPorts(ctx context.Context, binary string) (map[int]bool, error) {
	probeCtx, cancel := context.WithTimeout(ctx, tunnelProbeTimeout)
	defer cancel()
	output, err := proc.CommandContext(probeCtx, binary, "funnel", "status", "--json").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("could not inspect Tailscale Funnel status: %w", err)
	}
	var payload struct {
		TCP         map[string]any  `json:"TCP"`
		Web         map[string]any  `json:"Web"`
		AllowFunnel map[string]bool `json:"AllowFunnel"`
	}
	if err := json.Unmarshal(output, &payload); err != nil {
		return nil, fmt.Errorf("could not parse Tailscale Funnel status: %w", err)
	}
	occupied := map[int]bool{}
	for _, group := range []map[string]any{payload.TCP, payload.Web} {
		for key := range group {
			collectPortKey(key, occupied)
		}
	}
	for key, enabled := range payload.AllowFunnel {
		if enabled {
			collectPortKey(key, occupied)
		}
	}
	return occupied, nil
}

var tailscalePortKeyPattern = regexp.MustCompile(`(?::|^)(\d+)$`)

func collectPortKey(key string, occupied map[int]bool) {
	match := tailscalePortKeyPattern.FindStringSubmatch(strings.TrimSpace(key))
	if len(match) != 2 {
		return
	}
	port, err := strconv.Atoi(match[1])
	if err == nil && port > 0 {
		occupied[port] = true
	}
}

func allocateTailscaleFunnelPort(occupied map[int]bool, exposureID string) (int, error) {
	tailscalePortMu.Lock()
	defer tailscalePortMu.Unlock()
	for _, port := range tailscaleFunnelPorts {
		if occupied[port] {
			continue
		}
		if _, reserved := tailscaleReservedPorts[port]; reserved {
			continue
		}
		tailscaleReservedPorts[port] = exposureID
		return port, nil
	}
	return 0, fmt.Errorf("All Tailscale Funnel ports (443, 8443, and 10000) are already in use.")
}

func releaseTailscaleFunnelPort(port int, exposureID string) {
	tailscalePortMu.Lock()
	if tailscaleReservedPorts[port] == exposureID {
		delete(tailscaleReservedPorts, port)
	}
	tailscalePortMu.Unlock()
}

func (p *tailscaleFunnelProvider) Open(ctx context.Context, exposureID string, target map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	binary := tailscaleBinary()
	status, dnsName, err := probeTailscaleFunnel(ctx, binary)
	if err != nil {
		reason, _ := status["reason"].(string)
		if reason == "" {
			reason = err.Error()
		}
		if events.OnEvent != nil {
			events.OnEvent("error", "", "", "", reason)
		}
		return nil, errors.New(reason)
	}
	statusMap, _ := status["detail"].(string)
	if statusMap != "" {
		dnsName = statusMap
	}
	occupied, err := occupiedTailscaleFunnelPorts(ctx, binary)
	if err != nil {
		if events.OnEvent != nil {
			events.OnEvent("error", "", "", "", err.Error())
		}
		return nil, err
	}
	port, err := allocateTailscaleFunnelPort(occupied, exposureID)
	if err != nil {
		if events.OnEvent != nil {
			events.OnEvent("error", "", "", "", err.Error())
		}
		return nil, err
	}
	host, _ := target["host"].(string)
	portTarget := anyInt(target["port"])
	if events.OnEvent != nil {
		events.OnEvent("connecting", "", "", "Starting Tailscale Funnel...", "")
	}
	cmd := proc.Command(binary, "funnel", fmt.Sprintf("--https=%d", port), formatTunnelTargetURL(host, portTarget))
	url := "https://" + dnsName
	if port != 443 {
		url = fmt.Sprintf("%s:%d", url, port)
	}
	handle, err := startTunnelCLIProcessWithShutdownHook(cmd, ctx, events, func(handle *tunnelCLIProcessHandle, line string) bool {
		if !strings.Contains(strings.ToLower(line), "available on the internet") {
			return false
		}
		handle.reportReady(url, "stable", "")
		return true
	}, proc.ShutdownProcessTree, func() {
		releaseTailscaleFunnelPort(port, exposureID)
	})
	if err != nil {
		releaseTailscaleFunnelPort(port, exposureID)
		return nil, fmt.Errorf("could not start Tailscale Funnel: %w", err)
	}
	return handle, nil
}

var _ = net.JoinHostPort
