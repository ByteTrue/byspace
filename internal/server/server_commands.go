package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/schedule"
	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// commandPort is the shared mutation surface for the WebSocket RPC handlers and MCP tool
// executors. Transport adapters decode, authorize and encode frames/tool results; commands
// own the durable transition and send broadcasts as notifications, never as their result.
type commandPort struct {
	s *Server
}

func (s *Server) commands() *commandPort { return &commandPort{s: s} }

type terminalCreateInput struct {
	DefaultColors *terminal.DefaultColors
	Cwd           string
	WorkspaceID   string
	AgentID       string
	Name          string
	Command       string
	Args          []string
	Rows          uint16
	Cols          uint16
}

// createTerminal resolves the working directory, starts the PTY, registers the terminal and
// announces it through the shared terminal directory notification. It returns the same terminal
// payload used by both the WebSocket response and MCP tools.
func (c *commandPort) createTerminal(ctx context.Context, input terminalCreateInput) (map[string]any, error) {
	s := c.s
	cwd := strings.TrimSpace(input.Cwd)
	if cwd == "" && strings.TrimSpace(input.AgentID) != "" {
		if rec, err := s.store.GetAgent(input.AgentID); err == nil && rec != nil {
			cwd = rec.Cwd
		}
	}
	if cwd == "" && strings.TrimSpace(input.WorkspaceID) != "" {
		if ws, ok := s.workspaceRecord(input.WorkspaceID); ok {
			cwd = ws.Cwd
		}
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}

	release, err := s.reserveWorkspaceWriterStart(input.WorkspaceID, cwd)
	if err != nil {
		return nil, err
	}
	defer release()
	rows, cols := input.Rows, input.Cols
	if rows == 0 {
		rows = 24
	}
	if cols == 0 {
		cols = 80
	}

	var b [6]byte
	_, _ = rand.Read(b[:])
	termID := "term_" + hex.EncodeToString(b[:])
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = "Terminal"
	}

	sess, err := s.startTerminalSession(terminal.StartOptions{
		ID:            termID,
		DefaultColors: input.DefaultColors,
		Name:          name,
		Cwd:           cwd,
		WorkspaceID:   input.WorkspaceID,
		Command:       s.resolveTerminalCommand(input.Command),
		Args:          input.Args,
		Env:           home.ExternalProcessEnv(workspace.WithoutInheritedWorkspacePorts(os.Environ()), s.terminalWorktreeEnv(ctx, input.WorkspaceID, cwd)),
		Rows:          rows,
		Cols:          cols,
		ActivityURL:   s.terminalActivityURL(),
		// Activity travels inside terminals_changed rather than as its own message,
		// because the client already replaces its terminal list from that payload.
		OnActivityChange: func(_state, reason string) {
			s.terminalActivityChanged(termID, cwd, input.WorkspaceID, reason)
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	s.broadcastTerminalsChanged(sess.Cwd, sess.WorkspaceID)
	s.watchTerminal(sess)
	return terminalInfoPayload(sess, time.Now().UnixMilli()), nil
}

func (c *commandPort) killTerminal(terminalID string) error {
	s := c.s
	s.mu.Lock()
	pending := s.pendingTerminalCloses[terminalID]
	if slot, sess := s.terminalSessionLocked(terminalID); sess != nil {
		pending = s.detachTerminalLocked(slot, sess)
	}
	s.mu.Unlock()
	if pending == nil {
		return fmt.Errorf("Terminal %s not found", terminalID)
	}
	return s.waitTerminalClose(pending)
}

type terminalInput struct {
	DefaultColors *terminal.DefaultColors
	Type          string
	Data          string
	Rows          int
	Cols          int
	Row           int
	Col           int
	Button        int
	Action        string
	Intent        string
}

func (c *commandPort) sendTerminalInput(terminalID string, message *terminalInput, sink frameSink) error {
	if message == nil {
		return fmt.Errorf("missing terminal input")
	}
	sess := c.s.queries().terminalSession(terminalID)
	if sess == nil {
		return fmt.Errorf("Terminal %s not found", terminalID)
	}
	switch message.Type {
	case "input":
		return sess.WriteInput([]byte(message.Data))
	case "resize", "palette":
		c.s.applyTerminalControl(c.s.terminalBindingForID(sink, terminalID), *message)
	case "mouse":
		seq := "\x1b[<" + intToString(message.Button) + ";" + intToString(message.Col+1) + ";" + intToString(message.Row+1) +
			map[string]string{"down": "M", "up": "m", "move": "M"}[message.Action]
		return sess.WriteInput([]byte(seq))
	default:
		return fmt.Errorf("unknown terminal input %q", message.Type)
	}
	return nil
}

// startWorkspaceScript runs the shared script-start transition and publishes the resulting
// script status notification for both WebSocket and MCP callers.
func (c *commandPort) startWorkspaceScript(ctx context.Context, workspaceID, name string) (map[string]any, error) {
	script, err := c.s.startWorkspaceScript(ctx, workspaceID, name)
	c.s.broadcastScriptStatus(workspaceID)
	return script, err
}

// stopWorkspaceScript runs the shared script-stop transition, publishes the status notification
// and returns the resulting snapshot for the requester.
func (c *commandPort) stopWorkspaceScript(workspaceID, name string) map[string]any {
	c.s.stopWorkspaceScript(workspaceID, name)
	script := c.s.workspaceScriptSnapshot(workspaceID, name)
	c.s.broadcastScriptStatus(workspaceID)
	return script
}

func (c *commandPort) createSchedule(input schedule.CreateInput) (*schedule.StoredSchedule, error) {
	return c.s.schedules.Create(input)
}

func (c *commandPort) createOrReplaceSchedule(input schedule.CreateInput) (*schedule.StoredSchedule, error) {
	return c.s.schedules.CreateOrReplace(input)
}

func (c *commandPort) updateSchedule(input schedule.UpdateInput) (*schedule.StoredSchedule, error) {
	return c.s.schedules.Update(input)
}

func (c *commandPort) pauseSchedule(id string) (*schedule.StoredSchedule, error) {
	return c.s.schedules.Pause(id)
}

func (c *commandPort) resumeSchedule(id string) (*schedule.StoredSchedule, error) {
	return c.s.schedules.Resume(id)
}

func (c *commandPort) deleteSchedule(id string) error {
	return c.s.schedules.Delete(id)
}

func (c *commandPort) runScheduleOnce(ctx context.Context, id string) (*schedule.StoredSchedule, error) {
	return c.s.schedules.RunOnce(context.WithoutCancel(ctx), id)
}
