package proc

import (
	"strconv"
	"strings"
)

type processIdentityQuery func(pid int) (string, bool, error)

// rootStartFromIdentity reads the root's start time back out of the identity a capture recorded,
// so the tree stays anchored on the process the caller spawned even after its PID is recycled.
// A missing or unparsable identity is not an anchor.
func rootStartFromIdentity(identity string) (int64, bool) {
	trimmed := strings.TrimSpace(identity)
	if trimmed == "" {
		return 0, false
	}
	value, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || value <= 0 {
		return 0, false
	}
	return value, true
}

// CaptureProcessIdentity records the root's start identity. An empty value is not trusted by
// shutdown: it means the process exited before capture or the platform query failed.
func CaptureProcessIdentity(pid int) string {
	return captureProcessIdentity(queryProcessIdentityPlatform, pid)
}

func captureProcessIdentity(query processIdentityQuery, pid int) string {
	identity, _, err := query(pid)
	if err != nil {
		return ""
	}
	return identity
}

// ProcessStillMatches reports whether pid is alive and still the process whose start identity
// was captured. A missing identity falls back to plain liveness. An identity query failure is
// treated as still running so an unverifiable process is never dropped early.
func ProcessStillMatches(pid int, identity string) bool {
	return processStillMatches(queryProcessIdentityPlatform, pid, identity)
}

func processStillMatches(query processIdentityQuery, pid int, identity string) bool {
	if pid <= 0 || !ProcessAlive(pid) {
		return false
	}
	if identity == "" {
		return true
	}
	current, exists, err := query(pid)
	if err != nil {
		return true
	}
	if !exists {
		return false
	}
	return current != "" && current == identity
}

func processIdentityMatches(pid int, identity string) bool {
	return processIdentityMatchesWith(queryProcessIdentityPlatform, pid, identity)
}

func processIdentityMatchesWith(query processIdentityQuery, pid int, identity string) bool {
	if identity == "" {
		return false
	}
	current, exists, err := query(pid)
	if err != nil {
		return false
	}
	// Only an authoritative absent-root result permits signaling the original group/descendants.
	// A live root must still have exactly the identity captured at spawn.
	return !exists || (current != "" && current == identity)
}
