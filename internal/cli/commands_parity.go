package cli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

func runAgentGroupCmd(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return runList(nil, stdout)
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "ls", "list":
		return runList(rest, stdout)
	case "profile":
		return runAgentProfile(rest, stdout)
	case "run", "create":
		return runAgentPrompt(rest, stdout)
	case "logs":
		return runLogs(rest, stdout)
	case "wait":
		return runWait(rest, stdout)
	case "send":
		return runAgentSend(rest, stdout)
	case "stop", "cancel":
		return runAgentStop(rest, stdout)
	case "archive":
		return runAgentArchive(rest, stdout)
	case "delete", "rm", "kill":
		return runAgentDelete(rest, stdout)
	case "inspect":
		return runAgentInspect(rest, stdout)
	case "detach":
		return runAgentDetach(rest, stdout)
	case "resolve-handoff":
		return runAgentResolveHandoff(rest, stdout)
	case "update":
		return runAgentUpdate(rest, stdout)
	case "import":
		return runAgentImport(rest, stdout)
	case "reload", "refresh":
		return runAgentReload(rest, stdout)
	case "open":
		// `agent open` reports which daemon an agent lives on — the server id — so a script can
		// talk to the right host. Routing it to inspect printed the whole agent instead, which
		// answers a different question.
		return runAgentOpen(rest, stdout)
	case "attach":
		return runAgentInspect(rest, stdout)
	case "mode":
		return runAgentMode(rest, stdout)
	default:
		return fmt.Errorf("unknown agent subcommand %q", sub)
	}
}

func runAgentArchive(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("archive", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	// Archiving a running agent interrupts its turn. That is destructive enough that it has to be
	// asked for explicitly — silently killing a run the user forgot about loses work they paid for.
	force := fs.Bool("force", false, "interrupt a running agent before archiving")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: byspace archive [--force] [--addr host:port] <agent-id>")
	}
	agentID := fs.Arg(0)
	// A longer budget than the other commands: cancelling a running turn waits for the provider to
	// settle, which can take seconds on a large context. Ten seconds made `--force` fail with a
	// timeout while the archive itself had already happened.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "agent.get.request",
		"requestId": "cli_arch_status",
		"agentId":   agentID,
	}); err != nil {
		return err
	}
	fetched, err := waitSessionResp(ctx, ws, "agent.get.response", "")
	if err != nil {
		return err
	}
	agent, _ := fetched["agent"].(map[string]any)
	if status, _ := agent["status"].(string); status == "running" {
		if !*force {
			return fmt.Errorf("%s is running; pass --force to interrupt it and archive", agentID)
		}
		// Cancel first so the archive does not race a turn that is still writing its transcript.
		// A cancel that does not answer is not fatal: the archive below is what the caller asked
		// for, and reporting a timeout while the agent got archived is the worst of both answers.
		if err := sendSessionReq(ctx, ws, map[string]any{
			"type":      "agent.cancel.request",
			"requestId": "cli_arch_cancel",
			"agentId":   agentID,
		}); err != nil {
			return err
		}
		_, _ = waitSessionResp(ctx, ws, "agent.cancel.response", "")
	}

	if err := removeAgent(ctx, ws, agentID, "agent.archive.request", "agent_archived"); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "archived %s\n", agentID)
	return nil
}

func runAgentDelete(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("delete", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: byspace rm [--addr host:port] <agent-id>")
	}
	agentID := fs.Arg(0)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	if err := removeAgent(ctx, ws, agentID, "agent.delete.request", "agent_deleted"); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "deleted %s\n", agentID)
	return nil
}

// agent_archived is broadcast to every client. Another socket's successful
// archive must not acknowledge this request while its own result is pending.
func removeAgent(ctx context.Context, ws cliWS, agentID, requestType, responseType string) error {
	requestID := rand.Text()
	if err := sendSessionReq(ctx, ws, map[string]any{
		"type": requestType, "requestId": requestID, "agentId": agentID,
	}); err != nil {
		return err
	}
	for {
		payload, err := waitSessionResp(ctx, ws, responseType, "")
		if err != nil {
			return err
		}
		if payload["requestId"] == requestID && payload["agentId"] == agentID {
			return nil
		}
	}
}

func runAgentUpdate(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	name := fs.String("name", "", "agent title")
	model := fs.String("model", "", "model id")
	thinking := fs.String("thinking", "", "thinking level")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: byspace agent update [options] <agent-id>")
	}
	agentID := fs.Arg(0)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	if *name != "" {
		_ = sendSessionReq(ctx, ws, map[string]any{
			"type":      "agent.update.request",
			"requestId": "cli_upd_1",
			"agentId":   agentID,
			"name":      *name,
		})
		_, _ = waitSessionResp(ctx, ws, "agent.update.response", "")
	}
	if *model != "" || *thinking != "" {
		cfg := map[string]any{}
		if *model != "" {
			cfg["modelId"] = *model
		}
		if *thinking != "" {
			cfg["thinkingOptionId"] = *thinking
		}
		_ = sendSessionReq(ctx, ws, map[string]any{
			"type":      "agent.config.apply.request",
			"requestId": "cli_cfg_1",
			"agentId":   agentID,
			"config":    cfg,
		})
		_, _ = waitSessionResp(ctx, ws, "agent.config.apply.response", "")
	}
	fmt.Fprintf(stdout, "updated %s\n", agentID)
	return nil
}

func runAgentImport(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	cwd := fs.String("cwd", "", "working directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: byspace agent import [--cwd <dir>] <session-file>")
	}
	handle := fs.Arg(0)
	workCwd := *cwd
	if workCwd == "" {
		workCwd, _ = os.Getwd()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	_ = sendSessionReq(ctx, ws, map[string]any{
		"type":             "agent.import.request",
		"requestId":        "cli_imp_1",
		"provider":         "pi",
		"providerHandleId": handle,
		"cwd":              workCwd,
	})
	resp, err := waitSessionResp(ctx, ws, "agent.import.response", "agent_resumed")
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, resp["agentId"])
	return nil
}

func runAgentReload(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("reload", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: byspace agent reload <agent-id>")
	}
	agentID := fs.Arg(0)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	_ = sendSessionReq(ctx, ws, map[string]any{
		"type":      "agent.refresh.request",
		"requestId": "cli_rel_1",
		"agentId":   agentID,
	})
	_, err = waitSessionResp(ctx, ws, "agent.refresh.response", "agent_refreshed")
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "reloaded %s\n", agentID)
	return nil
}

func runProjectGroupCmd(args []string, stdout io.Writer) error {
	sub := "ls"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}
	fs := flag.NewFlagSet("project "+sub, flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	resetName := fs.Bool("reset", false, "rename: clear the custom name and use the directory name")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(rest); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Argument checks run before dialling: a missing <name> is the user's mistake, and reporting
	// "connection refused" instead hides it behind an unrelated error.
	if sub == "rename" {
		// --reset clears the custom name and falls back to the directory name, which is the only way
		// to undo a rename. Passing "" positionally would be read by the daemon as "no change".
		if *resetName && fs.NArg() < 1 {
			return errors.New("usage: byspace project rename --reset <project-id>")
		}
		if !*resetName && fs.NArg() < 2 {
			return errors.New("usage: byspace project rename [--reset] <project-id> <name>")
		}
	}

	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	switch sub {
	case "ls", "list":
		_ = sendSessionReq(ctx, ws, map[string]any{"type": "project.list.request", "requestId": "cli_pl"})
		resp, err := waitSessionResp(ctx, ws, "project.list.response", "")
		if err != nil {
			return err
		}
		if *asJSON {
			b, _ := json.MarshalIndent(resp["projects"], "", "  ")
			fmt.Fprintln(stdout, string(b))
			return nil
		}
		projects, _ := resp["projects"].([]any)
		for _, item := range projects {
			if m, ok := item.(map[string]any); ok {
				fmt.Fprintf(stdout, "%-18s  %-20s  %s\n", m["projectId"], m["projectDisplayName"], m["projectRootPath"])
			}
		}
		return nil

	case "create", "add":
		cwd := fs.Arg(0)
		if cwd == "" {
			cwd, _ = os.Getwd()
		}
		_ = sendSessionReq(ctx, ws, map[string]any{"type": "project.add.request", "requestId": "cli_pa", "cwd": cwd})
		resp, err := waitSessionResp(ctx, ws, "project.add.response", "")
		if err != nil {
			return err
		}
		if message, _ := resp["error"].(string); message != "" {
			return errors.New(message)
		}
		b, _ := json.MarshalIndent(resp["project"], "", "  ")
		fmt.Fprintln(stdout, string(b))
		return nil

	case "rename":
		renameRequest := map[string]any{
			"type":      "project.rename.request",
			"requestId": "cli_pr",
			"projectId": fs.Arg(0),
		}
		if *resetName {
			renameRequest["customName"] = nil
		} else {
			renameRequest["customName"] = fs.Arg(1)
		}
		_ = sendSessionReq(ctx, ws, renameRequest)
		_, err := waitSessionResp(ctx, ws, "project.rename.response", "")
		return err

	case "delete", "rm", "remove":
		if fs.NArg() < 1 {
			return errors.New("usage: byspace project delete <project-id>")
		}
		_ = sendSessionReq(ctx, ws, map[string]any{
			"type":      "project.remove.request",
			"requestId": "cli_pd",
			"projectId": fs.Arg(0),
		})
		_, err := waitSessionResp(ctx, ws, "project.remove.response", "")
		return err

	default:
		return fmt.Errorf("unknown project subcommand %q", sub)
	}
}

func runWorkspaceGroupCmd(args []string, stdout io.Writer) error {
	sub := "ls"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}
	fs := flag.NewFlagSet("workspace "+sub, flag.ContinueOnError)
	var force bool
	if sub == "archive" {
		fs.BoolVar(&force, "force", false, "confirm removal of uncommitted changes")
	}
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	asJSON := fs.Bool("json", false, "output JSON")
	// `workspace create` flags. --path defaults to the positional argument (or the current
	// directory), and --project attaches the workspace to an existing project instead of creating one.
	wsPath := fs.String("path", "", "local directory or source checkout (default: the positional argument)")
	wsProject := fs.String("project", "", "existing project id")
	parse := fs.Parse
	if sub == "archive" {
		parse = func(args []string) error { return parseInterspersedChiefFlags(fs, args) }
	}
	if err := parse(rest); err != nil {
		return err
	}

	timeout := 10 * time.Second
	if sub == "archive" {
		// Match worktree archive: process shutdown and removal precede the final response.
		timeout = time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	switch sub {
	case "ls", "list":
		_ = sendSessionReq(ctx, ws, map[string]any{"type": "workspace.list.request", "requestId": "cli_wl"})
		resp, err := waitSessionResp(ctx, ws, "workspace.list.response", "")
		if err != nil {
			return err
		}
		if *asJSON {
			b, _ := json.MarshalIndent(resp["entries"], "", "  ")
			fmt.Fprintln(stdout, string(b))
			return nil
		}
		entries, _ := resp["entries"].([]any)
		for _, item := range entries {
			if m, ok := item.(map[string]any); ok {
				fmt.Fprintf(stdout, "%-18s  %-20s  %s\n", m["id"], m["name"], m["workspaceDirectory"])
			}
		}
		return nil

	case "create":
		cwd := strings.TrimSpace(*wsPath)
		if cwd == "" {
			cwd = fs.Arg(0)
		}
		if cwd == "" {
			cwd, _ = os.Getwd()
		}
		source := map[string]any{"kind": "directory", "path": cwd}
		if project := strings.TrimSpace(*wsProject); project != "" {
			source["projectId"] = project
		}
		createRequest := map[string]any{"type": "workspace.create.request", "requestId": "cli_wc", "source": source}
		_ = sendSessionReq(ctx, ws, createRequest)
		resp, err := waitSessionResp(ctx, ws, "workspace.create.response", "")
		if err != nil {
			return err
		}
		if errStr, _ := resp["error"].(string); errStr != "" {
			return errors.New(errStr)
		}
		b, _ := json.MarshalIndent(resp["workspace"], "", "  ")
		fmt.Fprintln(stdout, string(b))
		return nil

	case "setup":
		// Runs the project's setup commands for a worktree. This is also the action that clears
		// an untrusted from-a-PR workspace's block, so "Run setup to allow them" is actionable
		// from a terminal.
		if fs.NArg() < 1 {
			return errors.New("usage: byspace workspace setup <workspace-id>")
		}
		workspaceID := fs.Arg(0)
		if err := sendSessionReq(ctx, ws, map[string]any{"type": "workspace.setup.get_status.request", "requestId": "cli_ws_source", "workspaceId": workspaceID}); err != nil {
			return err
		}
		current, err := waitSessionResp(ctx, ws, "workspace.setup.get_status.response", "")
		if err != nil {
			return err
		}
		request := map[string]any{"type": "workspace.setup.run.request", "requestId": "cli_ws_setup", "workspaceId": workspaceID}
		snapshot, _ := current["snapshot"].(map[string]any)
		if source, ok := snapshot["blockedSource"]; ok {
			request["approveSource"] = source
		}
		if err := sendSessionReq(ctx, ws, request); err != nil {
			return err
		}
		resp, respErr := waitSessionResp(ctx, ws, "workspace.setup.run.response", "")
		if respErr != nil {
			return respErr
		}
		if *asJSON {
			b, _ := json.MarshalIndent(resp, "", "  ")
			fmt.Fprintln(stdout, string(b))
			return nil
		}
		status, _ := resp["status"].(string)
		fmt.Fprintf(stdout, "setup %s: %s\n", workspaceID, status)
		if failure, _ := resp["error"].(string); failure != "" {
			return errors.New(failure)
		}
		return nil

	case "archive":
		if fs.NArg() < 1 {
			return errors.New("usage: byspace workspace archive <workspace-id> [--force]")
		}
		workspaceID := fs.Arg(0)
		payload, err := sendWorkspaceArchive(ctx, ws, workspaceID, "cli_wa", force)
		if err != nil {
			return err
		}
		if *asJSON {
			b, _ := json.MarshalIndent(payload, "", "  ")
			fmt.Fprintln(stdout, string(b))
			return nil
		}
		printWorkspaceArchiveResult(stdout, workspaceID, payload)
		return nil

	default:
		return fmt.Errorf("unknown workspace subcommand %q", sub)
	}
}

func runTerminalGroupCmd(args []string, stdout io.Writer) error {
	sub := "ls"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}
	fs := flag.NewFlagSet("terminal "+sub, flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	cwd := fs.String("cwd", "", "working directory")
	workspaceID := fs.String("workspace", "", "workspace to open the terminal in")
	name := fs.String("name", "Terminal", "terminal name")
	// capture's flags. The daemon has supported start/end/stripAnsi since the capture was ported;
	// the CLI simply never exposed them, so `terminal capture` could only dump the whole screen.
	start := fs.Int("start", 0, "first line to capture (negative counts from the end)")
	end := fs.Int("end", 0, "last line to capture (0 means the end)")
	scrollback := fs.Bool("S", false, "include scrollback, not just the visible screen")
	fs.BoolVar(scrollback, "scrollback", false, "include scrollback, not just the visible screen")
	ansi := fs.Bool("ansi", false, "keep ANSI escape sequences instead of stripping them")
	literal := fs.Bool("l", false, "send keys literally (no escape interpretation)")
	fs.BoolVar(literal, "literal", false, "send keys literally (no escape interpretation)")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	workCwd := *cwd
	if sub == "ls" || sub == "list" || sub == "create" {
		if flagWasSet(fs, "cwd") && strings.TrimSpace(workCwd) == "" {
			return errors.New("--cwd cannot be empty")
		}
		if sub == "create" && workCwd == "" {
			workCwd = "."
		}
		if workCwd != "" {
			resolvedCwd, err := resolveCallerPath(workCwd)
			if err != nil {
				return err
			}
			workCwd = resolvedCwd
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	switch sub {
	case "ls", "list":
		if err := sendSessionReq(ctx, ws, map[string]any{"type": "terminal.list.request", "requestId": "cli_tl", "cwd": workCwd}); err != nil {
			return err
		}
		resp, err := waitSessionResp(ctx, ws, "terminal.list.response", "")
		if err != nil {
			return err
		}
		terms, _ := resp["terminals"].([]any)
		for _, item := range terms {
			if m, ok := item.(map[string]any); ok {
				fmt.Fprintf(stdout, "%-12s  %-16s  %s\n", m["id"], m["name"], m["cwd"])
			}
		}
		return nil

	case "create":
		createRequest := map[string]any{
			"type":      "terminal.create.request",
			"requestId": "cli_tc",
			"cwd":       workCwd,
			"name":      *name,
		}
		if workspace := strings.TrimSpace(*workspaceID); workspace != "" {
			createRequest["workspaceId"] = workspace
		}
		if err := sendSessionReq(ctx, ws, createRequest); err != nil {
			return err
		}
		resp, err := waitSessionResp(ctx, ws, "terminal.create.response", "")
		if err != nil {
			return err
		}
		if message, _ := resp["error"].(string); message != "" {
			return fmt.Errorf("could not create Terminal in %q: %s", workCwd, message)
		}
		created, _ := resp["terminal"].(map[string]any)
		id, _ := created["id"].(string)
		if id == "" {
			return errors.New("Host did not return a Terminal ID")
		}
		_, err = fmt.Fprintln(stdout, id)
		return err

	case "kill":
		if fs.NArg() < 1 {
			return errors.New("usage: byspace terminal kill <terminal-id>")
		}
		_ = sendSessionReq(ctx, ws, map[string]any{
			"type":       "terminal.kill.request",
			"requestId":  "cli_tk",
			"terminalId": fs.Arg(0),
		})
		_, err := waitSessionResp(ctx, ws, "terminal.kill.response", "")
		return err

	case "capture":
		if fs.NArg() < 1 {
			return errors.New("usage: byspace terminal capture <terminal-id>")
		}
		captureRequest := map[string]any{
			"type":       "terminal.capture.request",
			"requestId":  "cli_tcap",
			"terminalId": fs.Arg(0),
			// stripAnsi is the inverse of the flag: the default keeps escape codes out of a
			// terminal dump, and --ansi asks for them back.
			"stripAnsi": !*ansi,
		}
		if *scrollback {
			// A negative start reaches into the scrollback without needing a separate field.
			captureRequest["start"] = -1
		}
		if *start != 0 {
			captureRequest["start"] = *start
		}
		if *end != 0 {
			captureRequest["end"] = *end
		}
		if err := sendSessionReq(ctx, ws, captureRequest); err != nil {
			return err
		}
		resp, err := waitSessionResp(ctx, ws, "terminal.capture.response", "")
		if err != nil {
			return err
		}
		if lines, ok := resp["lines"].([]any); ok {
			for _, l := range lines {
				if s, ok := l.(string); ok {
					fmt.Fprintln(stdout, s)
				}
			}
		}
		return nil

	case "send-keys":
		if fs.NArg() < 2 {
			return errors.New("usage: byspace terminal send-keys <terminal-id> <keys>")
		}
		// Without --literal the arguments are a line to type, so a newline is appended (that is
		// what "send keys then Enter" means). With --literal the bytes go through unchanged, which
		// is the only way to send a control character like Ctrl-C: appending a newline to it would
		// turn an interrupt into an interrupt plus an empty command.
		data := strings.Join(fs.Args()[1:], " ")
		if !*literal {
			data += "\n"
		}
		if err := sendSessionReq(ctx, ws, map[string]any{
			"type":       "terminal.input.request",
			"requestId":  "cli_terminal_keys_1",
			"terminalId": fs.Arg(0),
			"message":    map[string]any{"type": "input", "data": data},
		}); err != nil {
			return err
		}
		return nil

	default:
		return fmt.Errorf("unknown terminal subcommand %q", sub)
	}
}

func runProviderGroupCmd(args []string, stdout io.Writer) error {
	if len(args) > 0 && args[0] == "add" {
		return runProviderAddCmd(args[1:], stdout)
	}
	if len(args) > 0 && args[0] == "check" {
		return runProviderCheckCmd(args[1:], stdout)
	}
	sub := "ls"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}
	fs := flag.NewFlagSet("provider "+sub, flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	if err := fs.Parse(rest); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	switch sub {
	case "ls", "list":
		_ = sendSessionReq(ctx, ws, map[string]any{"type": "provider.availability.list.request", "requestId": "cli_pvl"})
		resp, err := waitSessionResp(ctx, ws, "provider.availability.list.response", "")
		if err != nil {
			return err
		}
		b, _ := json.MarshalIndent(resp["providers"], "", "  ")
		fmt.Fprintln(stdout, string(b))
		return nil

	case "models":
		provider := "pi"
		if fs.NArg() > 0 {
			provider = fs.Arg(0)
		}
		_ = sendSessionReq(ctx, ws, map[string]any{"type": "provider.models.list.request", "requestId": "cli_pvm", "provider": provider})
		resp, err := waitSessionResp(ctx, ws, "provider.models.list.response", "")
		if err != nil {
			return err
		}
		b, _ := json.MarshalIndent(resp["models"], "", "  ")
		fmt.Fprintln(stdout, string(b))
		return nil

	case "diagnostic":
		provider := "pi"
		if fs.NArg() > 0 {
			provider = fs.Arg(0)
		}
		_ = sendSessionReq(ctx, ws, map[string]any{"type": "provider.diagnostic.get.request", "requestId": "cli_pvd", "provider": provider})
		resp, err := waitSessionResp(ctx, ws, "provider.diagnostic.get.response", "")
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, resp["diagnostic"])
		return nil

	default:
		return fmt.Errorf("unknown provider subcommand %q", sub)
	}
}

func runScriptGroupCmd(args []string, stdout io.Writer) error {
	sub := "ls"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}
	fs := flag.NewFlagSet("script "+sub, flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	wsID := fs.String("workspace", "", "workspace ID")
	if err := fs.Parse(rest); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	switch sub {
	case "ls", "list":
		_ = sendSessionReq(ctx, ws, map[string]any{
			"type":        "workspace.script.list.request",
			"requestId":   "cli_scl",
			"workspaceId": *wsID,
		})
		resp, err := waitSessionResp(ctx, ws, "workspace.script.list.response", "")
		if err != nil {
			return err
		}
		b, _ := json.MarshalIndent(resp["scripts"], "", "  ")
		fmt.Fprintln(stdout, string(b))
		return nil

	case "start":
		if fs.NArg() < 1 {
			return errors.New("usage: byspace script start [--workspace <id>] <script-name>")
		}
		_ = sendSessionReq(ctx, ws, map[string]any{
			"type":        "workspace.script.start.request",
			"requestId":   "cli_scs",
			"workspaceId": *wsID,
			"scriptName":  fs.Arg(0),
		})
		resp, err := waitSessionResp(ctx, ws, "workspace.script.start.response", "")
		if err != nil {
			return err
		}
		if errText, _ := resp["error"].(string); errText != "" {
			return errors.New(errText)
		}
		// A service script's whole point is the URL: printing the terminal id told the user nothing about which
		// address to open, and for a service script there is no terminal to look at.
		if script, ok := resp["script"].(map[string]any); ok {
			if port, ok := script["port"].(float64); ok && port > 0 {
				fmt.Fprintf(stdout, "http://localhost:%d\n", int(port))
				return nil
			}
		}
		if termID := resp["terminalId"]; termID != nil {
			fmt.Fprintln(stdout, termID)
			return nil
		}
		fmt.Fprintln(stdout, "started")
		return nil

	case "stop":
		if fs.NArg() < 1 {
			return errors.New("usage: byspace script stop [--workspace <id>] <script-name>")
		}
		_ = sendSessionReq(ctx, ws, map[string]any{
			"type":        "workspace.script.stop.request",
			"requestId":   "cli_scst",
			"workspaceId": *wsID,
			"scriptName":  fs.Arg(0),
		})
		_, err := waitSessionResp(ctx, ws, "workspace.script.stop.response", "")
		return err

	default:
		return fmt.Errorf("unknown script subcommand %q", sub)
	}
}

func runPermitGroupCmd(args []string, stdout io.Writer) error {
	sub := "ls"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}
	fs := flag.NewFlagSet("permit "+sub, flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	agentID := fs.String("agent", "", "agent ID")
	// `--input` replaces the tool call's parameters before it runs, which is how a user narrows an
	// over-broad command instead of denying it outright. `--interrupt` stops the agent after a
	// denial — the difference between "not this time" and "stop, I need to rethink".
	modifiedInput := fs.String("input", "", "modified tool input as JSON (allow only)")
	expectedRequirement := fs.String("requirement", "", "expected approval requirement as JSON from permit ls (required for Muse approvals)")
	interrupt := fs.Bool("interrupt", false, "stop the agent after denying")
	if err := fs.Parse(rest); err != nil {
		return err
	}

	// Both checks run before dialling: a bad --input or a nonsensical --interrupt is the user's
	// mistake, and reporting "connection refused" instead hides it.
	var permissionInput map[string]any
	if text := strings.TrimSpace(*modifiedInput); text != "" {
		if err := json.Unmarshal([]byte(text), &permissionInput); err != nil {
			return fmt.Errorf("--input is not valid JSON: %w", err)
		}
	}
	var requirement map[string]any
	if text := strings.TrimSpace(*expectedRequirement); text != "" {
		if err := json.Unmarshal([]byte(text), &requirement); err != nil {
			return fmt.Errorf("--requirement must be a JSON object: %w", err)
		}
		if len(requirement) == 0 {
			return errors.New("--requirement must be a non-empty JSON object from permit ls")
		}
	}
	if *interrupt && sub != "deny" {
		// "Stop after this denial" makes no sense on an allow: it would ask the agent to stop
		// immediately after being permitted to continue.
		return errors.New("--interrupt only applies to deny")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	switch sub {
	case "ls", "list":
		_ = sendSessionReq(ctx, ws, map[string]any{"type": "agent.list.request", "requestId": "cli_pmls"})
		resp, err := waitSessionResp(ctx, ws, "agent.list.response", "")
		if err != nil {
			return err
		}
		entries, _ := resp["entries"].([]any)
		for _, it := range entries {
			if entry, ok := it.(map[string]any); ok {
				m, _ := entry["agent"].(map[string]any)
				if *agentID != "" && m["id"] != *agentID {
					continue
				}
				if perms, ok := m["pendingPermissions"].([]any); ok && len(perms) > 0 {
					b, _ := json.MarshalIndent(perms, "", "  ")
					fmt.Fprintf(stdout, "Agent %s:\n%s\n", m["id"], string(b))
				}
			}
		}
		return nil

	case "allow", "deny":
		if fs.NArg() < 2 {
			return fmt.Errorf("usage: byspace permit %s <agent-id> <request-id> [answer]", sub)
		}
		aid := fs.Arg(0)
		reqID := fs.Arg(1)
		ans := ""
		if fs.NArg() >= 3 {
			ans = strings.Join(fs.Args()[2:], " ")
		}
		behavior := "allow"
		if sub == "deny" {
			behavior = "deny"
		}

		response := map[string]any{"behavior": behavior}
		// Never fetch and substitute a newer stage for the requirement the user inspected.
		if requirement != nil {
			response["metadata"] = map[string]any{"requirementId": requirement}
		}
		if permissionInput != nil {
			response["updatedInput"] = permissionInput
		} else {
			response["updatedInput"] = map[string]any{
				"answers": map[string]any{"Answer": ans},
			}
		}
		if *interrupt {
			response["interrupt"] = true
		}

		if err := sendSessionReq(ctx, ws, map[string]any{
			"type":      "agent.permission.respond.request",
			"agentId":   aid,
			"requestId": reqID,
			"response":  response,
		}); err != nil {
			return err
		}
		if err := waitPermitAdmission(ctx, ws, aid, reqID); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s %s accepted\n", behavior, reqID)
		return nil

	default:
		return fmt.Errorf("unknown permit subcommand %q", sub)
	}
}

func runCloneCmd(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("clone", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: byspace clone <repo> [target-directory]")
	}
	repo := fs.Arg(0)
	targetDir := ""
	if fs.NArg() >= 2 {
		targetDir = fs.Arg(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	_ = sendSessionReq(ctx, ws, map[string]any{
		"type":            "project.github.clone.request",
		"requestId":       "cli_clone_1",
		"repo":            repo,
		"targetDirectory": targetDir,
	})
	resp, err := waitSessionResp(ctx, ws, "project.github.clone.response", "")
	if err != nil {
		return err
	}
	if errMsg, _ := resp["error"].(string); errMsg != "" {
		return errors.New(errMsg)
	}
	fmt.Fprintln(stdout, resp["checkoutPath"])
	return nil
}

func runOpenCmd(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cwd := fs.Arg(0)
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	_ = sendSessionReq(ctx, ws, map[string]any{
		"type":      "project.open.request",
		"requestId": "cli_open_1",
		"cwd":       cwd,
	})
	resp, err := waitSessionResp(ctx, ws, "project.open.response", "")
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(resp["workspace"], "", "  ")
	fmt.Fprintln(stdout, string(b))
	return nil
}

// runAgentMode lists or sets an agent's provider mode.
//
// Listing first is what makes setting discoverable: mode ids are provider URLs
// ("https://agentclientprotocol.com/protocol/session-modes#plan"), not something a user guesses.
func runAgentMode(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("agent mode", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: byspace agent mode <agent-id> [mode-id]")
	}
	agentID := fs.Arg(0)
	modeID := ""
	if fs.NArg() > 1 {
		modeID = fs.Arg(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "agent.get.request",
		"requestId": "cli_mode_fetch",
		"agentId":   agentID,
	}); err != nil {
		return err
	}
	fetched, err := waitSessionResp(ctx, ws, "agent.get.response", "")
	if err != nil {
		return err
	}

	if modeID == "" {
		agent, _ := fetched["agent"].(map[string]any)
		modes, _ := agent["availableModes"].([]any)
		if *asJSON {
			return writeJSON(stdout, modes)
		}
		if len(modes) == 0 {
			fmt.Fprintln(stdout, "This agent's provider exposes no modes.")
			return nil
		}
		current, _ := agent["modeId"].(string)
		rows := make([][]string, 0, len(modes))
		for _, raw := range modes {
			mode, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			id, _ := mode["id"].(string)
			label, _ := mode["label"].(string)
			description, _ := mode["description"].(string)
			marker := ""
			if id == current {
				marker = "*"
			}
			rows = append(rows, []string{marker, id, label, description})
		}
		return renderTable(stdout, []string{"", "MODE", "LABEL", "DESCRIPTION"}, rows)
	}

	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "agent.mode.set.request",
		"requestId": "cli_mode_set",
		"agentId":   agentID,
		"modeId":    modeID,
	}); err != nil {
		return err
	}
	resp, err := waitSessionResp(ctx, ws, "agent.mode.set.response", "")
	if err != nil {
		return err
	}
	if message, _ := resp["error"].(string); message != "" {
		return errors.New(message)
	}
	if *asJSON {
		return writeJSON(stdout, resp)
	}
	fmt.Fprintf(stdout, "%s → %s\n", agentID, modeID)
	return nil
}

// runAgentOpen prints the server id an agent belongs to.
//
// Ported from commands/agent/open.ts. The node CLI defaults --server to the local daemon and prints
// what the daemon reports, so a caller that already knows the host does not have to pass it.
func runAgentOpen(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("agent open", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	serverFlag := fs.String("server", "", "server id (defaults to the local daemon)")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if explicit := strings.TrimSpace(*serverFlag); explicit != "" {
		if *asJSON {
			return writeJSON(stdout, map[string]any{"serverId": explicit})
		}
		fmt.Fprintln(stdout, explicit)
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	// The hello answer was captured during the dial; the protocol has no "ask again" message, and
	// inventing one would be a wire change for a field already on hand.
	info := serverInfoFor(ws)
	if info == nil {
		return errors.New("the daemon did not report a server id")
	}
	serverID, _ := info["serverId"].(string)
	if strings.TrimSpace(serverID) == "" {
		return errors.New("the daemon did not report a server id")
	}
	if *asJSON {
		return writeJSON(stdout, map[string]any{"serverId": serverID})
	}
	fmt.Fprintln(stdout, serverID)
	return nil
}
