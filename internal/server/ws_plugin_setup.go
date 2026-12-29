package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/proc"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// setupSnapshot is the in-memory record of a worktree setup run (matches WorkspaceSetupSnapshotSchema).
type workspaceSetupRun struct {
	done     chan struct{}
	cmd      *exec.Cmd
	identity string
	stopping bool
}

type setupSnapshot struct {
	WorkspaceID string
	Status      string // "running" | "completed" | "failed" | "blocked"
	// BlockedSource names the change request a gate stopped for.
	BlockedSource *store.UntrustedSource
	WorktreePath  string
	BranchName    string
	Log           strings.Builder
	Commands      []map[string]any
	Error         *string
	mu            sync.Mutex
}

// handleWorkspaceSetupProject serves workspace.setup.run.request and workspace.setup.get_status.request.
// It runs the project's `setup` commands from byspace.json inside a real PTY-free shell and streams nothing
// the frontend does not ask for, keeping the snapshot available for later status polls.
func (s *Server) handleWorkspaceSetupProject(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var req struct {
		RequestID     string                 `json:"requestId"`
		WorkspaceID   string                 `json:"workspaceId"`
		ApproveSource *store.UntrustedSource `json:"approveSource"`
	}
	_ = json.Unmarshal(raw, &req)

	if msgType == "workspace.setup.get_status.request" {
		s.mu.Lock()
		snap := s.setupSnapshots[req.WorkspaceID]
		s.mu.Unlock()
		// A restored workspace may have no in-memory run, or an old successful one.
		if rec := s.findWorkspaceRecord(req.WorkspaceID); rec != nil && rec.ArchivedAt == nil {
			if source, err := checkoutBlock(*rec); err != nil {
				reason := err.Error()
				snap = &setupSnapshot{WorkspaceID: req.WorkspaceID, Status: "failed", WorktreePath: rec.Cwd, Error: &reason}
			} else if source != nil {
				reason := workspace.AutomationBlockedError{Source: *source}.Error()
				snap = &setupSnapshot{WorkspaceID: req.WorkspaceID, Status: "blocked", WorktreePath: rec.Cwd, Error: &reason, BlockedSource: source}
			} else if snap != nil && snap.BlockedSource != nil {
				snap = nil
			}
		}
		// The wire shape, not the struct: marshalling the snapshot directly sends the Go field
		// names ("Status", "Log" as `{}`) and the client's schema rejects the whole message, which
		// leaves it with no snapshot at all — no setup entry in the header menu, no banner.
		var snapshot any
		if snap != nil {
			snapshot = s.setupSnapshotPayload(snap)["snapshot"]
		}
		_ = s.sendSessionMsg(ctx, sink, "workspace.setup.get_status.response", map[string]any{
			"requestId":   req.RequestID,
			"workspaceId": req.WorkspaceID,
			"snapshot":    snapshot,
		})
		return
	}

	workspaces, err := s.store.ListWorkspaces()
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "workspace.setup.run.response", map[string]any{
			"requestId":   req.RequestID,
			"workspaceId": req.WorkspaceID,
			"started":     false,
			"error":       err.Error(),
		})
		return
	}
	var target *store.WorkspaceRecord
	for i := range workspaces {
		if workspaces[i].WorkspaceID == req.WorkspaceID {
			target = &workspaces[i]
			break
		}
	}
	if target == nil {
		errText := "workspace not found"
		_ = s.sendSessionMsg(ctx, sink, "workspace.setup.run.response", map[string]any{
			"requestId":   req.RequestID,
			"workspaceId": req.WorkspaceID,
			"started":     false,
			"error":       errText,
		})
		return
	}

	// Retry carries no consent. Run setup must name the exact source shown in the warning.
	if target.ArchivedAt != nil {
		_ = s.sendSessionMsg(ctx, sink, "workspace.setup.run.response", map[string]any{"requestId": req.RequestID, "workspaceId": req.WorkspaceID, "started": false, "error": "workspace archived"})
		return
	}
	source, err := checkoutBlock(*target)
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "workspace.setup.run.response", map[string]any{"requestId": req.RequestID, "workspaceId": req.WorkspaceID, "started": false, "error": err.Error()})
		return
	}
	if !sameSource(source, req.ApproveSource) {
		reason := "workspace source changed"
		if source != nil {
			reason = workspace.AutomationBlockedError{Source: *source}.Error()
			s.broadcastSetupProgress(&setupSnapshot{WorkspaceID: req.WorkspaceID, Status: "blocked", WorktreePath: target.Cwd, Error: &reason, BlockedSource: source})
		}
		_ = s.sendSessionMsg(ctx, sink, "workspace.setup.run.response", map[string]any{"requestId": req.RequestID, "workspaceId": req.WorkspaceID, "started": false, "error": reason})
		return
	}
	if source != nil {
		updated, err := s.store.UpdateWorkspace(req.WorkspaceID, func(rec *store.WorkspaceRecord) error {
			if rec.ArchivedAt != nil || rec.Cwd != target.Cwd || !sameSource(rec.UntrustedSource, target.UntrustedSource) {
				return errors.New("workspace changed during approval")
			}
			rec.ApprovedSource = source
			rec.UntrustedSource = nil
			rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			return nil
		})
		if err != nil {
			_ = s.sendSessionMsg(ctx, sink, "workspace.setup.run.response", map[string]any{
				"requestId":   req.RequestID,
				"workspaceId": req.WorkspaceID,
				"started":     false,
				"error":       err.Error(),
			})
			return
		}
		if updated == nil {
			_ = s.sendSessionMsg(ctx, sink, "workspace.setup.run.response", map[string]any{
				"requestId":   req.RequestID,
				"workspaceId": req.WorkspaceID,
				"started":     false,
				"error":       "workspace not found",
			})
			return
		}
		target = updated
	}

	commands := workspace.ReadSetupCommands(target.Cwd)
	if len(commands) == 0 && source == nil {
		_ = s.sendSessionMsg(ctx, sink, "workspace.setup.run.response", map[string]any{
			"requestId":   req.RequestID,
			"workspaceId": req.WorkspaceID,
			"started":     false,
			"error":       "no setup commands configured in byspace.json",
		})
		return
	}

	branch := ""
	if target.Branch != nil {
		branch = *target.Branch
	}
	run, err := s.reserveWorkspaceSetup(req.WorkspaceID)
	var setupError any
	if err != nil {
		setupError = err.Error()
	}
	_ = s.sendSessionMsg(ctx, sink, "workspace.setup.run.response", map[string]any{
		"requestId":   req.RequestID,
		"workspaceId": req.WorkspaceID,
		"started":     err == nil,
		"error":       setupError,
	})
	if run != nil {
		go s.executeWorkspaceSetup(run, target.WorkspaceID, target.Cwd, branch, commands)
	}
}

// worktreeIdentityEnv resolves the BYSPACE_SOURCE_CHECKOUT_PATH / BYSPACE_WORKTREE_PATH /
// BYSPACE_BRANCH_NAME overlay for a workspace lifecycle process. The stored MainRepoRoot is
// authoritative; git is the fallback for a path with no record. An
// empty branch is read from the checkout. Setup, teardown, scripts, and services all share this so
// the documented contract holds uniformly.
func (s *Server) worktreeIdentityEnv(ctx context.Context, workspaceID, cwd, branch string) map[string]string {
	source := ""
	if rec := s.findWorkspaceRecord(workspaceID); rec != nil && rec.MainRepoRoot != nil {
		source = strings.TrimSpace(*rec.MainRepoRoot)
	}
	if source == "" {
		source = workspace.WorktreeMainRepoRoot(ctx, cwd)
	}
	if branch == "" {
		branch, _ = workspace.BranchName(ctx, cwd)
	}
	return workspace.WorktreeIdentityEnv(source, cwd, branch)
}

func (s *Server) runWorkspaceSetup(workspaceID, cwd, branch string, commands []string) {
	run, err := s.reserveWorkspaceSetup(workspaceID)
	if err == nil && run != nil {
		s.executeWorkspaceSetup(run, workspaceID, cwd, branch, commands)
	}
}

func (s *Server) reserveWorkspaceSetup(workspaceID string) (*workspaceSetupRun, error) {
	// Bridge admission to setupRuns registration, which preview checks.
	release, err := s.reserveWorkspaceWriterStart(workspaceID, "")
	if err != nil {
		return nil, err
	}
	defer release()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idleRestartCommitted {
		return nil, errIdleRestartCommitted
	}
	// One run per workspace. Two concurrent setups of the same worktree race on the same
	// node_modules and lockfiles, and the second one's failure looks like the project is broken.
	// A duplicate request is dropped rather than queued: the caller wanted the setup done, and it is.
	s.setupRunsMu.Lock()
	defer s.setupRunsMu.Unlock()
	if s.setupRuns == nil {
		s.setupRuns = make(map[string]*workspaceSetupRun)
	}
	if s.setupRuns[workspaceID] != nil {
		return nil, nil
	}
	run := &workspaceSetupRun{done: make(chan struct{})}
	s.setupRuns[workspaceID] = run
	return run, nil
}

func (s *Server) executeWorkspaceSetup(run *workspaceSetupRun, workspaceID, cwd, branch string, commands []string) {
	defer func() {
		s.setupRunsMu.Lock()
		delete(s.setupRuns, workspaceID)
		close(run.done)
		s.setupRunsMu.Unlock()
	}()

	// Never run a project's setup commands in a worktree checked out from someone else's change
	// request: that byspace.json belongs to the author, and running it is running their code.
	target, source, gateErr := s.automationTarget(workspaceID)
	if gateErr == nil && !pathutil.AreEquivalent(target, cwd) {
		gateErr = errors.New("workspace changed during setup")
	}
	if gateErr != nil {
		reason := gateErr.Error()
		snap := &setupSnapshot{
			WorkspaceID:   workspaceID,
			Status:        "blocked",
			WorktreePath:  cwd,
			BranchName:    branch,
			Error:         &reason,
			BlockedSource: source,
		}
		s.mu.Lock()
		s.setupSnapshots[workspaceID] = snap
		s.mu.Unlock()
		s.broadcastSetupProgress(snap)
		return
	}

	snap := &setupSnapshot{
		WorkspaceID:  workspaceID,
		Status:       "running",
		WorktreePath: cwd,
		BranchName:   branch,
	}
	s.mu.Lock()
	s.setupSnapshots[workspaceID] = snap
	s.mu.Unlock()

	s.broadcastSetupProgress(snap)

	// The documented worktree contract: setup commands can reach the source checkout, this
	// worktree, and the branch (e.g. to copy machine-local .env). Resolved once, not per command.
	identityEnv := s.worktreeIdentityEnv(context.Background(), workspaceID, cwd, branch)

	fail := func(msg string) {
		snap.mu.Lock()
		if snap.Error != nil && *snap.Error == "workspace archived" {
			snap.mu.Unlock()
			return
		}
		snap.Status = "failed"
		snap.Error = &msg
		snap.mu.Unlock()
		s.broadcastSetupProgress(snap)
	}

	for index, command := range commands {
		s.setupRunsMu.Lock()
		stopping := run.stopping
		s.setupRunsMu.Unlock()
		if stopping {
			return
		}
		startedAt := time.Now()
		snap.mu.Lock()
		snap.Log.WriteString("$ " + command + "\n")
		snap.Commands = append(snap.Commands, map[string]any{
			"index":    index + 1,
			"command":  command,
			"cwd":      cwd,
			"log":      "",
			"status":   "running",
			"exitCode": nil,
		})
		snap.mu.Unlock()
		s.broadcastSetupProgress(snap)

		// bash -c, not -lc: a project-authored command must not depend on the user's login
		// shell files, which can change PATH or cd elsewhere.
		invocation := workspace.BuildShellInvocation(command)
		cmd := proc.Command(invocation.Shell, invocation.Args...)
		cmd.SysProcAttr = proc.OwnProcessGroup(cmd.SysProcAttr)
		cmd.Dir = cwd
		// SanitizedShellEnv after ExternalProcessEnv: BASH_ENV would make a non-interactive
		// bash source an arbitrary file before the project command runs.
		cmd.Env = workspace.SanitizedShellEnv(home.ExternalProcessEnv(os.Environ(), map[string]string{"CI": "1", "BYSPACE_WORKSPACE_SETUP": "1"}, identityEnv))
		var output bytes.Buffer
		cmd.Stdout = &output
		cmd.Stderr = &output
		// Publishing and starting under the same lock closes the stop-versus-start race: archive
		// either prevents this command from starting or sees its live PID.
		s.setupRunsMu.Lock()
		if run.stopping {
			s.setupRunsMu.Unlock()
			return
		}
		run.cmd = cmd
		err := cmd.Start()
		if err == nil {
			run.identity = proc.CaptureProcessIdentity(cmd.Process.Pid)
		}
		s.setupRunsMu.Unlock()
		if err == nil {
			err = cmd.Wait()
		}
		s.setupRunsMu.Lock()
		run.cmd = nil
		s.setupRunsMu.Unlock()
		out := output.Bytes()
		snap.mu.Lock()
		snap.Log.Write(out)
		exitCode := 0
		if err != nil {
			exitCode = 1
			if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() > 0 {
				exitCode = cmd.ProcessState.ExitCode()
			}
		}
		status := "completed"
		if err != nil {
			status = "failed"
		}
		// The running entry written above is replaced in place so the client sees one row per
		// command whose status flips, not a duplicate pair.
		snap.Commands[index] = map[string]any{
			"index":      index + 1,
			"command":    command,
			"cwd":        cwd,
			"log":        string(out),
			"status":     status,
			"exitCode":   exitCode,
			"durationMs": time.Since(startedAt).Milliseconds(),
		}
		snap.mu.Unlock()

		s.broadcastSetupProgress(snap)
		if err != nil {
			fail("setup command failed: " + command)
			return
		}
	}

	snap.mu.Lock()
	if snap.Status == "running" {
		snap.Status = "completed"
	}
	snap.mu.Unlock()
	s.broadcastSetupProgress(snap)
}

func (s *Server) setupSnapshotPayload(snap *setupSnapshot) map[string]any {
	snap.mu.Lock()
	logText := snap.Log.String()
	const maxLog = 64 * 1024
	if len(logText) > maxLog {
		logText = logText[len(logText)-maxLog:]
	}
	snapshot := map[string]any{
		"status": snap.Status,
		"detail": map[string]any{
			"type":         "worktree_setup",
			"worktreePath": snap.WorktreePath,
			"branchName":   snap.BranchName,
			"log":          logText,
			"commands":     commandsPayload(snap.Commands),
		},
		"error": snap.Error,
	}
	snap.mu.Unlock()
	// Optional and not nullable, so it is omitted rather than sent as null.
	if source := blockedSourcePayload(snap.BlockedSource); source != nil {
		snapshot["blockedSource"] = source
	}
	return map[string]any{"workspaceId": snap.WorkspaceID, "snapshot": snapshot}
}

func (s *Server) broadcastSetupProgress(snap *setupSnapshot) {
	snap.mu.Lock()
	logText := snap.Log.String()
	const maxLog = 64 * 1024
	if len(logText) > maxLog {
		logText = logText[len(logText)-maxLog:]
	}
	payload := map[string]any{
		"workspaceId": snap.WorkspaceID,
		"status":      snap.Status,
		"detail": map[string]any{
			"type":         "worktree_setup",
			"worktreePath": snap.WorktreePath,
			"branchName":   snap.BranchName,
			"log":          logText,
			"commands":     commandsPayload(snap.Commands),
			"truncated":    len(snap.Log.String()) > maxLog,
		},
		"error": snap.Error,
	}
	snap.mu.Unlock()
	// Set only when a change-request gate stopped the run, so the banner can name the PR the user
	// has to trust instead of showing a bare failure. The field is optional and NOT nullable: an
	// explicit null fails the client's schema and it drops the whole message.
	if source := blockedSourcePayload(snap.BlockedSource); source != nil {
		payload["blockedSource"] = source
	}
	s.broadcastSessionMsg("workspace_setup_progress", payload)
}

type workspaceScriptSession interface {
	Terminate() error
	Exited() <-chan struct{}
	ExitCode() *int
}

// workspaceScript is one running (or stopped) entry from byspace.json's `scripts` map.
type workspaceScript struct {
	WorkspaceID string
	Name        string
	Command     string
	Status      string // "starting" | "running" | "stopped" | "failed"
	IsService   bool
	Port        int
	StartedAt   string
	FinishedAt  *string
	ExitCode    *int
	// terminalID is the terminal the script runs in. The client attaches to this id to show
	// the script's output, and WorkspaceScriptPayloadSchema carries it as `terminalId`.
	terminalID string
	// Keep the PTY session so stop can terminate the whole process tree.
	sess          workspaceScriptSession
	cancelStart   context.CancelFunc
	startDone     chan struct{}
	stopping      chan struct{}
	stopRequested bool
}

func (s *Server) scriptKey(workspaceID, name string) string {
	return workspaceID + "\x00" + name
}

// startWorkspaceScript launches a `byspace.json` script in its own shell and records it so
// later status polls and `script_status_update` broadcasts have something to report.
func (s *Server) startWorkspaceScript(ctx context.Context, workspaceID, name string) (map[string]any, error) {
	// Same gate as setup: the script command also comes from the change request author's
	// byspace.json, so it is their code.
	cwd, _, err := s.automationTarget(workspaceID)
	if err != nil {
		return nil, err
	}
	release, err := s.reserveWorkspaceWriterStart(workspaceID, cwd)
	if err != nil {
		return nil, err
	}
	defer release()
	configs := workspace.ReadScriptConfigs(cwd)
	scriptCfg, ok := configs[name]
	if !ok {
		return nil, fmt.Errorf("script %q is not defined in byspace.json", name)
	}
	command := scriptCfg.Command
	key := s.scriptKey(workspaceID, name)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	entry := &workspaceScript{
		WorkspaceID: workspaceID,
		Name:        name,
		Command:     command,
		IsService:   scriptCfg.IsService(),
		Status:      "starting",
		cancelStart: cancel,
		startDone:   make(chan struct{}),
	}
	// A port script can itself do work. Claim the name before running it.
	s.mu.Lock()
	previous := s.workspaceScripts[key]
	reserved := previous != nil && (previous.Status == "starting" || previous.Status == "running" || previous.stopping != nil)
	if reserved {
		s.mu.Unlock()
		return nil, fmt.Errorf("script %q is already running", name)
	}
	if s.workspaceScripts == nil {
		s.workspaceScripts = make(map[string]*workspaceScript)
	}
	s.workspaceScripts[key] = entry
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if entry.sess == nil && s.workspaceScripts[key] == entry {
			s.scriptPorts.release(entry, entry.Port)
			if previous == nil {
				delete(s.workspaceScripts, key)
			} else {
				s.workspaceScripts[key] = previous
			}
		}
		close(entry.startDone)
		s.mu.Unlock()
	}()

	// A service script is told which port to bind. Without this the dev server picks its own
	// and there is no stable URL to open. PORT is the framework convention;
	// WORKSPACE_SCRIPT_PORT is the explicit name.
	port := 0
	if scriptCfg.IsService() {
		preferred := 0
		if previous != nil {
			preferred = previous.Port
		}
		// Three strategies, in the order the project asked for them: a script that knows the
		// port, a constrained window, then any free port.
		switch {
		case strings.TrimSpace(scriptCfg.PortScript) != "":
			// The branch is part of the published contract (a port script may want to keep a
			// per-branch port). Ask the checkout rather than leaving the argument empty.
			branch, _ := workspace.BranchName(ctx, cwd)
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			// Let the bounded allocator finish before releasing ownership. Canceling
			// its shell alone can strand a child on Unix. A canceled launch never
			// consumes the result or starts a terminal.
			allocated, allocErr := AllocatePortFromScript(context.WithoutCancel(ctx), scriptCfg.PortScript, cwd, name, workspaceID, branch)
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if allocErr != nil {
				return nil, allocErr
			}
			// A project allocator may advertise an external listener. Only
			// another launch's reservation conflicts with its answer.
			if !s.scriptPorts.reserve(entry, allocated) {
				return nil, fmt.Errorf("port %d is already assigned to another script", allocated)
			}
			port = allocated
		case strings.TrimSpace(scriptCfg.PortRange) != "":
			window, rangeErr := ParsePortRange(scriptCfg.PortRange)
			if rangeErr != nil {
				return nil, rangeErr
			}
			allocated, allocErr := s.scriptPorts.AllocateFromRange(entry, window, preferred)
			if allocErr != nil {
				return nil, allocErr
			}
			port = allocated
		default:
			allocated, allocErr := s.scriptPorts.Allocate(entry, scriptCfg.Port, preferred)
			if allocErr != nil {
				return nil, allocErr
			}
			port = allocated
		}
	}

	s.mu.Lock()
	entry.Port = port
	s.mu.Unlock()

	// The session is started synchronously: the start response carries `terminalId` and the
	// caller attaches to that terminal by id, so returning before the terminal exists gives
	// the client nothing to attach to.
	//
	// bash -c, not -lc: a project-authored command must not depend on the user's login shell
	// files, which can change PATH or cd elsewhere.
	invocation := workspace.BuildShellInvocation(command)
	// Sanitized: BASH_ENV would make bash source an arbitrary file before the script runs, and
	// ExternalProcessEnv keeps the daemon's own identity out of the child.
	env := workspace.SanitizedShellEnv(home.ExternalProcessEnv(os.Environ(), s.worktreeIdentityEnv(ctx, workspaceID, cwd, "")))
	if port > 0 {
		env = append(env,
			fmt.Sprintf("PORT=%d", port),
			fmt.Sprintf("WORKSPACE_SCRIPT_PORT=%d", port),
		)
		// Sibling ports, so one script can find another. Collisions are rejected before spawn:
		// two scripts mapping to the same env name would shadow each other.
		if serviceEnv, envErr := workspace.BuildServiceEnv(name, s.listenAddr, s.servicePeers(workspaceID)); envErr == nil {
			for key, value := range serviceEnv {
				env = append(env, key+"="+value)
			}
		}
	}

	var idBytes [6]byte
	_, _ = rand.Read(idBytes[:])
	termID := "term_" + hex.EncodeToString(idBytes[:])
	// A real PTY, not a bare exec.Cmd: the client shows the script's output in a terminal tab
	// and attaches by terminalId, and a script the user cannot watch is a script they cannot
	// debug. The tab also survives the script exiting, so a failure is still readable afterwards.
	// ConPTY resolves a bare executable against Cwd instead of PATH.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scriptShell, startErr := exec.LookPath(invocation.Shell)
	var sess *terminal.Session
	if startErr == nil {
		sess, startErr = terminal.StartSession(terminal.StartOptions{
			ID:          termID,
			Name:        name,
			Cwd:         cwd,
			WorkspaceID: workspaceID,
			Command:     scriptShell,
			Args:        invocation.Args,
			Env:         env,
			ActivityURL: s.terminalActivityURL(),
			// Activity travels inside terminals_changed, the payload the client already replaces
			// its terminal list from.
			OnActivityChange: func(_state, reason string) {
				s.terminalActivityChanged(termID, cwd, workspaceID, reason)
			},
		})
	}
	if startErr != nil {
		return nil, startErr
	}

	s.registerTerminalSession(sess)
	s.mu.Lock()
	entry.sess = sess
	entry.terminalID = termID
	entry.Status = "running"
	entry.StartedAt = time.Now().UTC().Format(time.RFC3339Nano)
	// A stop that raced PTY creation cancels this launch. From here on
	// the registered session is directly stoppable by its owner.
	canceled := ctx.Err()
	entry.cancelStart = nil
	snapshot := *entry
	s.mu.Unlock()
	s.broadcastTerminalsChanged(cwd, workspaceID)

	go s.waitForWorkspaceScriptExit(entry)

	if canceled != nil {
		s.terminateWorkspaceScript(entry)
		return nil, canceled
	}
	return s.renderWorkspaceScript(&snapshot), nil
}

func (s *Server) waitForWorkspaceScriptExit(entry *workspaceScript) {
	<-entry.sess.Exited()

	code := entry.sess.ExitCode()
	finished := time.Now().UTC().Format(time.RFC3339Nano)
	s.mu.Lock()
	entry.FinishedAt = &finished
	entry.ExitCode = code
	// The PTY reports only the root exit. Once stop is requested, only tree
	// shutdown can release the port, even if a failed stop needs a retry.
	if !entry.stopRequested {
		s.scriptPorts.release(entry, entry.Port)
		entry.Status = "stopped"
		nonzeroExit := code != nil && *code != 0
		if nonzeroExit {
			entry.Status = "failed"
		}
	}
	s.mu.Unlock()
	s.closeWorkspaceScriptTunnelForTerminal(entry.WorkspaceID, entry.Name, entry.terminalID)
	s.broadcastScriptStatus(entry.WorkspaceID)
}

// stopWorkspaceScript terminates a running script.
//
// The process must actually be killed: flipping the status alone leaves it running and holding
// its port, so the UI reports "stopped" while the old build keeps serving — and the next start
// fails on a port that is already bound.
func (s *Server) stopWorkspaceScript(workspaceID, name string) {
	s.mu.Lock()
	entry := s.workspaceScripts[s.scriptKey(workspaceID, name)]
	if entry == nil {
		s.mu.Unlock()
		return
	}
	if entry.cancelStart != nil {
		entry.cancelStart()
		s.mu.Unlock()
		<-entry.startDone
		return
	}
	s.mu.Unlock()
	s.terminateWorkspaceScript(entry)
}

// Keep the exact generation reserved while Terminate drains its process tree.
func (s *Server) terminateWorkspaceScript(entry *workspaceScript) {
	s.mu.Lock()
	if done := entry.stopping; done != nil {
		s.mu.Unlock()
		<-done
		return
	}
	if entry.Status != "running" || entry.sess == nil {
		s.mu.Unlock()
		return
	}
	entry.stopRequested = true
	entry.stopping = make(chan struct{})
	sess := entry.sess
	s.mu.Unlock()

	err := sess.Terminate()
	if err != nil {
		slog.Warn("could not stop workspace script", "workspaceId", entry.WorkspaceID, "terminalId", entry.terminalID, "error", err)
	} else {
		s.closeWorkspaceScriptTunnelForTerminal(entry.WorkspaceID, entry.Name, entry.terminalID)
	}
	s.mu.Lock()
	// Terminate can confirm tree shutdown before the PTY waiter publishes exit.
	if err == nil {
		s.scriptPorts.release(entry, entry.Port)
		entry.Status = "stopped"
	}
	close(entry.stopping)
	entry.stopping = nil
	s.mu.Unlock()
}

// workspaceScriptSnapshot renders one script in the shape WorkspaceScriptPayloadSchema
// requires. Field names and the lifecycle/health enums are part of the wire contract; sending
// `name`/`status` instead makes the whole response fail client-side validation.
func (s *Server) workspaceScriptSnapshot(workspaceID, name string) map[string]any {
	s.mu.Lock()
	entry, ok := s.workspaceScripts[s.scriptKey(workspaceID, name)]
	if !ok {
		s.mu.Unlock()
		return nil
	}
	snapshot := *entry
	s.mu.Unlock()
	return s.renderWorkspaceScript(&snapshot)
}

// A service probe may block. Render a copy after releasing the server lock.
func (s *Server) renderWorkspaceScript(entry *workspaceScript) map[string]any {
	payload := workspaceScriptPayload(entry)
	runningService := entry.Status == "running" && entry.IsService && entry.Port > 0
	if runningService {
		if tunnel := s.scriptTunnelSnapshot(entry.WorkspaceID, entry.Name); tunnel != nil {
			payload["tunnel"] = tunnel
		}
	}
	return payload
}

// workspaceScriptPayload maps an entry onto WorkspaceScriptPayloadSchema.
func workspaceScriptPayload(entry *workspaceScript) map[string]any {
	lifecycle := "stopped"
	if entry.Status == "running" {
		lifecycle = "running"
	}
	scriptType := "script"
	var port any
	if entry.IsService {
		scriptType = "service"
		if entry.Port > 0 {
			port = entry.Port
		}
	}
	// A running service's health is whether anything is listening on its port. Without the
	// proxy subsystem that is the only signal available, and it is the one that matters to the
	// user: "it started" and "it is serving" are different facts.
	var health any
	if entry.IsService && entry.Status == "running" && entry.Port > 0 {
		if isPortOpen(entry.Port) {
			health = "healthy"
		} else {
			health = "unhealthy"
		}
	}
	// Nullable, not absent: the schema declares terminalId as a nullable optional, and an
	// empty string would be a terminal id that does not exist.
	var terminalID any
	if entry.terminalID != "" {
		terminalID = entry.terminalID
	}
	return map[string]any{
		"scriptName": entry.Name,
		"type":       scriptType,
		"port":       port,
		"lifecycle":  lifecycle,
		"health":     health,
		"exitCode":   entry.ExitCode,
		"terminalId": terminalID,
	}
}

// workspaceScriptsPayload renders every script the workspace's byspace.json defines, running
// or not. A configured script that has never been started still belongs in the list: the
// client renders its start menu from this, so hiding it until it runs would hide the only way
// to run it.
func (s *Server) workspaceScriptsPayload(workspaceID, cwd string) []map[string]any {
	defined := workspace.ReadScriptConfigs(cwd)

	snapshots := make([]workspaceScript, 0, len(defined))
	s.mu.Lock()
	for name, cfg := range defined {
		entry := s.workspaceScripts[s.scriptKey(workspaceID, name)]
		if entry == nil {
			entry = &workspaceScript{WorkspaceID: workspaceID, Name: name, Command: cfg.Command, Status: "stopped", IsService: cfg.IsService()}
		}
		snapshots = append(snapshots, *entry)
	}
	s.mu.Unlock()
	scripts := make([]map[string]any, 0, len(snapshots))
	for i := range snapshots {
		scripts = append(scripts, s.renderWorkspaceScript(&snapshots[i]))
	}

	// Sort by the wire field name: the payload carries `scriptName`, so sorting on `name`
	// compared nil values and left the list in map order.
	sort.Slice(scripts, func(i, j int) bool {
		return fmt.Sprint(scripts[i]["scriptName"]) < fmt.Sprint(scripts[j]["scriptName"])
	})
	return scripts
}

// workspaceDescriptor is buildWorkspaceDescriptor plus the script list. The descriptor is where
// the client looks for the scripts menu, so a descriptor without scripts has no entry point for
// any of them.
func (s *Server) workspaceDescriptor(ws store.WorkspaceRecord, prj store.ProjectRecord) map[string]any {
	checkoutMissing := isWorktreeCheckoutMissing(ws)
	out := buildWorkspaceDescriptorWithMissing(ws, prj, checkoutMissing)
	status, statusEnteredAt, activityAt := s.workspaceStatusMetadata(ws.WorkspaceID, ws.UpdatedAt)
	out["status"] = status
	out["statusEnteredAt"] = statusEnteredAt
	out["activityAt"] = activityAt
	out["scripts"] = s.workspaceScriptsPayload(ws.WorkspaceID, ws.Cwd)
	if !checkoutMissing && !ws.IsUnversionedProjectlessDirectory() {
		if stat := s.checkoutDiffStat(ws.Cwd); stat != nil {
			out["diffStat"] = stat
		}
		// A checkout's branch, dirtiness and remote are only known from git, and the stored record's
		// branch is set at creation and never tracks a later checkout. The composer's command center
		// reads gitRuntime.currentBranch, so a stale value names a branch the user left.
		if runtime := s.checkoutGitRuntime(ws.Cwd); runtime != nil {
			copied := make(map[string]any, len(runtime)+1)
			for k, v := range runtime {
				copied[k] = v
			}
			copied["isBySpaceOwnedWorktree"] = ws.IsBySpaceOwnedWorktree
			out["gitRuntime"] = copied
			if !isHomeWorkspaceRecord(ws) && out["projectKind"] == "git" && out["workspaceKind"] != "directory" {
				resolvedName := ""
				if branch, ok := copied["currentBranch"].(string); ok {
					if trimmed := strings.TrimSpace(branch); trimmed != "" && !strings.EqualFold(trimmed, "HEAD") {
						resolvedName = trimmed
					}
				}
				if resolvedName == "" {
					if sha := s.checkoutShortHeadSHA(ws.Cwd); sha != "" {
						resolvedName = sha
					}
				}
				if resolvedName != "" {
					resolvedName = workspaceNameForRecord(ws, resolvedName)
					out["name"] = resolvedName
					if placement, ok := out["project"].(map[string]any); ok {
						placement["workspaceName"] = resolvedName
					}
				}
			}
		}
		// The sidebar's PR badge: the checkout's PR as the background poll last saw it.
		if runtime, forge := s.prStatusRuntime(ws.Cwd); runtime != nil {
			out["githubRuntime"] = runtime
			if forge != "" {
				out["forge"] = forge
			}
		}
	}
	return out
}

// broadcastScriptStatus publishes the whole script list for a workspace, which is what
// `script_status_update` carries.
func (s *Server) broadcastScriptStatus(workspaceID string) {
	workspaces, _ := s.store.ListWorkspaces()
	var cwd string
	for _, ws := range workspaces {
		if ws.WorkspaceID == workspaceID {
			cwd = ws.Cwd
			break
		}
	}
	scripts := s.workspaceScriptsPayload(workspaceID, cwd)
	s.broadcastSessionMsg("script_status_update", map[string]any{
		"workspaceId": workspaceID,
		"scripts":     scripts,
	})
}

// servicePeers lists the workspace's running service scripts and their ports.
func (s *Server) servicePeers(workspaceID string) []workspace.ServicePeer {
	s.mu.Lock()
	defer s.mu.Unlock()
	peers := make([]workspace.ServicePeer, 0, 4)
	for _, entry := range s.workspaceScripts {
		if entry.WorkspaceID != workspaceID || !entry.IsService || entry.Port <= 0 {
			continue
		}
		peers = append(peers, workspace.ServicePeer{ScriptName: entry.Name, Port: entry.Port})
	}
	return peers
}

// isPortOpen reports whether something accepts connections on a loopback port.
//
// Deliberately a connect test rather than an HTTP request: workspace services are not required
// to speak HTTP, and a non-HTTP service that is listening is still healthy.
func isPortOpen(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// Check source and cwd together, so script config and the warning refer to
// the same workspace even if the registry changes during a Git probe.
func (s *Server) automationTarget(workspaceID string) (string, *store.UntrustedSource, error) {
	rec := s.findWorkspaceRecord(workspaceID)
	if rec == nil || rec.ArchivedAt != nil {
		return "", nil, errors.New("workspace unavailable")
	}
	source, err := checkoutBlock(*rec)
	if err != nil {
		return "", nil, err
	}
	if source != nil {
		return "", source, workspace.AutomationBlockedError{Source: *source}
	}
	return rec.Cwd, nil, nil
}

// blockedSourcePayload renders the wire shape, or nil when nothing blocked the run.
//
// Optional (not nullable) in the schema, so an absent gate must omit the key rather than send
// null — a null there fails validation and the client shows no banner at all.
// commandsPayload renders the finished-command list.
//
// A nil slice marshals to null, and the field is a required array: the client rejects the whole
// progress message, so a setup that has not finished its first command streams nothing at all.
func commandsPayload(commands []map[string]any) []map[string]any {
	if commands == nil {
		return []map[string]any{}
	}
	return slices.Clone(commands)
}

func blockedSourcePayload(source *store.UntrustedSource) any {
	if source == nil {
		return nil
	}
	return map[string]any{
		"kind":           "change_request",
		"forge":          source.Forge,
		"number":         source.Number,
		"headRepository": source.HeadRepository,
		"checkoutId":     source.CheckoutID,
	}
}
