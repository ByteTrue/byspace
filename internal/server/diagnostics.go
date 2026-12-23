package server

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// buildDaemonDiagnosticsReport renders the diagnostic text returned by diagnostics.request. The
// report is copied out of the app into bug reports, so it carries enough runtime context to explain
// a connection problem (version, environment, runtime config) while redacting credentials and
// pairing material from the log tail and every section.
func (s *Server) buildDaemonDiagnosticsReport() string {
	var b strings.Builder
	writeDiagnosticSection(&b, "BySpace diagnostics", []diagnosticEntry{
		{label: "Collected at", value: time.Now().UTC().Format(time.RFC3339Nano)},
		{label: "Server ID", value: s.serverID},
		{label: "Daemon version", value: s.version},
	})
	writeDiagnosticSection(&b, "Daemon process", []diagnosticEntry{
		{label: "PID", value: fmt.Sprintf("%d", os.Getpid())},
		{label: "Go", value: runtime.Version()},
		{label: "PATH", value: diagnosticEnvValue("PATH", "Path")},
		{label: "Shell", value: daemonShellValue()},
		{label: "Uptime", value: formatDiagnosticDuration(time.Since(s.startedAt))},
		{label: "BySpace home", value: s.homeDir},
		{label: "Goroutines", value: fmt.Sprintf("%d", runtime.NumGoroutine())},
		{label: "Memory", value: daemonMemorySummary()},
	})
	writeDiagnosticSection(&b, "Runtime config", s.runtimeConfigDiagnosticEntries())
	writeDiagnosticSection(&b, "System", []diagnosticEntry{
		{label: "OS", value: fmt.Sprintf("%s %s", runtime.GOOS, runtime.GOARCH)},
		{label: "CPUs", value: fmt.Sprintf("%d", runtime.NumCPU())},
	})
	writeDiagnosticSection(&b, "Daemon log tail", s.daemonLogTailDiagnosticEntries())
	return redactDiagnosticText(b.String(), s.diagnosticSensitiveValues())
}

type diagnosticEntry struct {
	label string
	value string
}

func writeDiagnosticSection(b *strings.Builder, title string, entries []diagnosticEntry) {
	if b.Len() > 0 {
		b.WriteString("\n\n")
	}
	b.WriteString(title)
	for _, entry := range entries {
		b.WriteString("\n  ")
		b.WriteString(entry.label)
		b.WriteString(": ")
		b.WriteString(entry.value)
	}
}

func (s *Server) runtimeConfigDiagnosticEntries() []diagnosticEntry {
	states := s.relayRuntimeEndpointStates()
	endpoints, err := s.effectiveRelayEndpoints()
	if err != nil {
		return []diagnosticEntry{
			{label: "Listen", value: formatListenKind(s.listenAddr)},
			{label: "Relay configuration error", value: err.Error()},
		}
	}
	enabled := false
	for _, endpoint := range endpoints {
		if endpoint.Enabled {
			enabled = true
			break
		}
	}
	connected := false
	connectedCount := 0
	for _, state := range states {
		if state.Status == RelayStatusConnected {
			connected = true
			connectedCount++
		}
	}
	return []diagnosticEntry{
		{label: "Listen", value: formatListenKind(s.listenAddr)},
		{label: "Relay enabled", value: fmt.Sprintf("%t", enabled)},
		{label: "Relay endpoints", value: fmt.Sprintf("%d", len(endpoints))},
		{label: "Relay connected", value: fmt.Sprintf("%t", connected)},
		{label: "Relay connected endpoints", value: fmt.Sprintf("%d", connectedCount)},
	}
}

func (s *Server) daemonLogTailDiagnosticEntries() []diagnosticEntry {
	logPath := filepath.Join(s.homeDir, "daemon.log")
	entries := []diagnosticEntry{{label: "Path", value: logPath}}
	data, err := os.ReadFile(logPath)
	if err != nil {
		entries = append(entries, diagnosticEntry{label: "Status", value: "unavailable"})
		return entries
	}
	if len(data) > 64*1024 {
		data = data[len(data)-64*1024:]
	}
	tail := strings.TrimRight(string(data), "\n")
	if tail == "" {
		entries = append(entries, diagnosticEntry{label: "Lines", value: "none"})
		return entries
	}
	entries = append(entries, diagnosticEntry{label: "Lines", value: tail})
	return entries
}

func (s *Server) diagnosticSensitiveValues() []string {
	values := []string{strings.TrimSpace(s.listenAddr)}
	for _, state := range s.relayRuntimeEndpointStates() {
		if strings.TrimSpace(state.Address) != "" {
			values = append(values, state.Address)
		}
		if state.LastError != nil && strings.TrimSpace(*state.LastError) != "" {
			values = append(values, *state.LastError)
		}
		if state.InternalAddress != nil && strings.TrimSpace(*state.InternalAddress) != "" {
			values = append(values, *state.InternalAddress)
		}
	}
	if endpoints, err := s.effectiveRelayEndpoints(); err == nil {
		for _, endpoint := range endpoints {
			if strings.TrimSpace(endpoint.Address) != "" {
				values = append(values, endpoint.Address)
			}
			if endpoint.InternalAddress != nil && strings.TrimSpace(*endpoint.InternalAddress) != "" {
				values = append(values, *endpoint.InternalAddress)
			}
		}
	} else if override := s.relayOverrideValue(); override != "" {
		values = append(values, override)
	}
	return values
}

func formatListenKind(listen string) string {
	trimmed := strings.TrimSpace(listen)
	if trimmed == "" {
		return "not configured"
	}
	switch {
	case strings.HasPrefix(trimmed, "unix://"), strings.HasPrefix(trimmed, "/"):
		return "local socket"
	case strings.HasPrefix(trimmed, "pipe://"), strings.HasPrefix(trimmed, `\\.\pipe\`):
		return "local pipe"
	default:
		return "direct TCP"
	}
}

func daemonShellValue() string {
	if shell := diagnosticEnvValue("SHELL"); shell != "unset" {
		return "SHELL=" + shell
	}
	if comspec := diagnosticEnvValue("ComSpec", "COMSPEC"); comspec != "unset" {
		return "ComSpec=" + comspec
	}
	return "unset"
}

func diagnosticEnvValue(names ...string) string {
	for _, name := range names {
		if value := os.Getenv(name); value != "" {
			return value
		}
	}
	lower := make(map[string]bool, len(names))
	for _, name := range names {
		lower[strings.ToLower(name)] = true
	}
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok && value != "" && lower[strings.ToLower(key)] {
			return value
		}
	}
	return "unset"
}

func daemonMemorySummary() string {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	return fmt.Sprintf("alloc=%s sys=%s", formatDiagnosticBytes(mem.Alloc), formatDiagnosticBytes(mem.Sys))
}

func formatDiagnosticDuration(duration time.Duration) string {
	seconds := int(duration.Seconds())
	if seconds < 0 {
		seconds = 0
	}
	hours := seconds / 3600
	minutes := (seconds % 3600) / 60
	remaining := seconds % 60
	if hours > 0 {
		return fmt.Sprintf("%dh %dm %ds", hours, minutes, remaining)
	}
	if minutes > 0 {
		return fmt.Sprintf("%dm %ds", minutes, remaining)
	}
	return fmt.Sprintf("%ds", remaining)
}

func formatDiagnosticBytes(bytes uint64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	value := float64(bytes)
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 {
		return fmt.Sprintf("%.0f %s", value, units[unit])
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}

var (
	diagnosticPairingSchemePattern = regexp.MustCompile(`(?i)\bbyspace://\S+`)
	diagnosticFragmentPattern      = regexp.MustCompile(`(?i)(#(?:offer|connect)=)[^\s"']+`)
	diagnosticPreimageGrantPattern = regexp.MustCompile(`(?i)\b(?:preimage|grant)\.v1\.[^\s"']+`)
	diagnosticRouteIDPattern       = regexp.MustCompile(`(?i)\brt-[a-z2-7]{20,}\b`)
	diagnosticInviteTokenPattern   = regexp.MustCompile(`byspace_inv_[A-Za-z0-9_-]+`)
	diagnosticQuerySecretPattern   = regexp.MustCompile(`(?i)([?&](?:password|invite|token|secret|key|publicKey|daemonPublicKeyB64|route|routeId|routeSecret|preimage|grant)=)[^&\s"']+`)
	diagnosticKeySecretPattern     = regexp.MustCompile(`(?i)(["']?(?:password|invite|token|secret|authorization|api[_-]?key|daemonPublicKeyB64|relayKey|routeId|routeSecret|secretB64Url|preimage|grant|publicKey)["']?\s*[:=]\s*)("[^"]+"|'[^']+'|[^\s,}]+)`)
)

func redactDiagnosticText(text string, sensitiveValues []string) string {
	redacted := text
	for _, value := range sensitiveValues {
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			redacted = strings.ReplaceAll(redacted, trimmed, "[redacted]")
		}
	}
	redacted = diagnosticPairingSchemePattern.ReplaceAllString(redacted, "byspace://[redacted]")
	redacted = diagnosticFragmentPattern.ReplaceAllString(redacted, "${1}[redacted]")
	redacted = diagnosticPreimageGrantPattern.ReplaceAllString(redacted, "[redacted]")
	redacted = diagnosticRouteIDPattern.ReplaceAllString(redacted, "rt-[redacted]")
	redacted = diagnosticInviteTokenPattern.ReplaceAllString(redacted, "[redacted]")
	redacted = diagnosticQuerySecretPattern.ReplaceAllString(redacted, "${1}[redacted]")
	redacted = diagnosticKeySecretPattern.ReplaceAllString(redacted, "${1}[redacted]")
	return redacted
}
