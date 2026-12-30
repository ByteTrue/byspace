package server

import (
	"bytes"
	"context"
	"fmt"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/workspace"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A reservation spans one launch, including the gap before the child binds.
// The previous script snapshot supplies a restart preference without holding
// the port after exit. Only the exact launch that claimed a port may free it.
type servicePortAllocator struct {
	mu     sync.Mutex
	owners map[int]*workspaceScript
}

func newServicePortAllocator() *servicePortAllocator {
	return &servicePortAllocator{owners: make(map[int]*workspaceScript)}
}

func (a *servicePortAllocator) reserve(entry *workspaceScript, port int) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.owners[port] != nil {
		return false
	}
	a.owners[port] = entry
	return true
}

func (a *servicePortAllocator) release(entry *workspaceScript, port int) {
	if port == 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.owners[port] == entry {
		delete(a.owners, port)
	}
}

func (a *servicePortAllocator) transfer(from, to *workspaceScript, port int) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.owners[port] != from {
		return false
	}
	a.owners[port] = to
	return true
}

// Claim before probing. A temporary listener on another launch's port
// could prevent the real service from binding it.
func (a *servicePortAllocator) reserveFree(entry *workspaceScript, port int) error {
	if !a.reserve(entry, port) {
		return fmt.Errorf("port %d requested by script %q is already assigned to another script", port, entry.Name)
	}
	if !isPortFree(port) {
		a.release(entry, port)
		return fmt.Errorf("port %d requested by script %q is already in use", port, entry.Name)
	}
	return nil
}

func (a *servicePortAllocator) Allocate(entry *workspaceScript, requested, preferred int) (int, error) {
	if requested > 0 {
		if err := a.reserveFree(entry, requested); err != nil {
			return 0, err
		}
		return requested, nil
	}
	if preferred > 0 {
		if a.reserveFree(entry, preferred) == nil {
			return preferred, nil
		}
	}
	// The OS cannot see reservations for services that have yet to bind.
	for range 10 {
		port, err := pickFreePort()
		if err != nil {
			return 0, err
		}
		if a.reserve(entry, port) {
			return port, nil
		}
	}
	return 0, fmt.Errorf("could not allocate a unique port for script %q after 10 attempts", entry.Name)
}

func pickFreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	if addr, ok := ln.Addr().(*net.TCPAddr); ok {
		return addr.Port, nil
	}
	return 0, fmt.Errorf("could not determine an allocated port")
}

func isPortFree(port int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// Port range allocation, ported from workspace-service-port-allocator.ts.
//
// Three strategies exist because different projects have different constraints: some need a
// fixed window (a firewall rule, a container port map), some need a project-specific script to
// decide (a port an external service already advertises), and everything else just wants any
// free port.

// PortRange is an inclusive window to allocate inside.
type PortRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// ParsePortRange reads "3000-3010" into a range.
func ParsePortRange(spec string) (PortRange, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return PortRange{}, fmt.Errorf("port range is empty")
	}
	startText, endText, found := strings.Cut(trimmed, "-")
	if !found {
		// A single port is a range of one.
		port, err := strconv.Atoi(trimmed)
		if err != nil || port < 1 || port > 65535 {
			return PortRange{}, fmt.Errorf("invalid port %q", spec)
		}
		return PortRange{Start: port, End: port}, nil
	}
	start, err1 := strconv.Atoi(strings.TrimSpace(startText))
	end, err2 := strconv.Atoi(strings.TrimSpace(endText))
	if err1 != nil || err2 != nil || start < 1 || end > 65535 || start > end {
		return PortRange{}, fmt.Errorf("invalid port range %q", spec)
	}
	return PortRange{Start: start, End: end}, nil
}

func (a *servicePortAllocator) AllocateFromRange(entry *workspaceScript, r PortRange, preferred int) (int, error) {
	inRange := preferred >= r.Start && preferred <= r.End
	if inRange {
		if a.reserveFree(entry, preferred) == nil {
			return preferred, nil
		}
	}
	for port := r.Start; port <= r.End; port++ {
		if a.reserveFree(entry, port) == nil {
			return port, nil
		}
	}
	return 0, fmt.Errorf("no free port in range %d-%d", r.Start, r.End)
}

// AllocatePortFromScript runs the project's port script and validates its answer.
//
// The script receives (scriptName, workspaceId, branchName, cwd) and prints one port on stdout.
// Its output is untrusted: an arbitrary number would be used as a bind port, so it is range
// checked before acceptance.
func AllocatePortFromScript(ctx context.Context, command, cwd, scriptName, workspaceID, branchName string) (int, error) {
	if strings.TrimSpace(command) == "" {
		return 0, fmt.Errorf("port script command is empty")
	}

	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// The script gets its four arguments positionally, and again in the environment. Both are part of
	// the contract: docs/worktrees.html tells authors the BYSPACE_* variables are set, while a script
	// that reads "$1" (or a language runtime's argv) must keep working too.
	//
	// The positional form is expressed inside the shell command rather than as extra exec arguments.
	// `bash -c "<cmd>" a b` binds `a` to $0 of the *shell*, and a script the command line invokes
	// does not inherit them — `node port.js` would start with an empty argv either way.
	invocation := workspace.PortScriptInvocation(command, []string{scriptName, workspaceID, branchName, cwd})
	cmd := proc.CommandContext(sctx, invocation.Shell, invocation.Args...)
	cmd.Dir = cwd
	cmd.Env = home.ExternalProcessEnv(workspace.WithoutInheritedWorkspacePorts(os.Environ()))
	cmd.Env = append(cmd.Env,
		"BYSPACE_SCRIPTNAME="+scriptName,
		"BYSPACE_WORKSPACE_ID="+workspaceID,
		"BYSPACE_BRANCH_NAME="+branchName,
		"BYSPACE_WORKTREE_PATH="+cwd,
	)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("port script failed: %w", err)
	}

	// Bound the output: a script that prints a log banner must not be parsed as a port.
	out := strings.TrimSpace(stdout.String())
	if len(out) > 1024 {
		out = out[:1024]
	}
	port, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("port script printed %q, which is not a port", strings.TrimSpace(out))
	}
	if port < 1 || port > 65535 {
		return 0, fmt.Errorf("port script returned out-of-range port %d", port)
	}
	return port, nil
}
