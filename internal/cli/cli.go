package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/config"
	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/local"
	"github.com/ByteTrue/byspace/internal/relay"
	"github.com/ByteTrue/byspace/internal/terminal"
)

type result = map[string]any

type commandFailure struct {
	code, message string
	details       any
}

func (e *commandFailure) Error() string { return e.code + ": " + e.message }

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 1 && args[0] == "__tts" {
		return daemon.ServeTTS()
	}
	if len(args) > 0 && args[0] == "relay" {
		return relay.Run(ctx, args[1:], stdout, stderr)
	}
	display := inspectDirectoryOutput(args)
	if display.help {
		_, err := io.WriteString(stdout, display.usage())
		return err
	}
	if display.version || (len(args) == 1 && (args[0] == "--version" || args[0] == "-v")) {
		_, err := fmt.Fprintln(stdout, daemon.Version)
		return err
	}
	if len(args) == 0 || slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		_, err := io.WriteString(stdout, usage)
		return err
	}
	if len(args) == 2 && (args[0] == "__pty" || args[0] == "__worker" || args[0] == "__supervise") {
		home, err := local.Home(args[1])
		if err != nil {
			return err
		}
		if err := local.Prepare(home); err != nil {
			return err
		}
		switch args[0] {
		case "__pty":
			return terminal.Serve(home)
		case "__worker":
			return daemon.ServeWorker(ctx, home, os.Stdin, stdout)
		case "__supervise":
			return daemon.Supervise(ctx, home, false, stdout)
		}
	}
	opt, err := parse(args)
	var out result
	if err == nil && opt.cmd == "provider" && len(opt.args) == 2 && opt.args[0] == "login" && opt.host == "" {
		return daemon.LoginProvider(ctx, opt.home, opt.args[1], stdout, stderr)
	}
	if err == nil {
		out, err = run(ctx, opt, stdout)
	}
	if err != nil {
		structured := (display.list || display.action != "") && (display.format == "json" || display.format == "yaml")
		if !opt.json && !structured {
			return err
		}
		code, message, ok := strings.Cut(err.Error(), ": ")
		if !ok || strings.ContainsAny(code, " /\\") {
			code, message = "COMMAND_FAILED", err.Error()
		}
		detail := result{"code": code, "message": message}
		var failure *commandFailure
		if errors.As(err, &failure) {
			detail["details"] = failure.details
		}
		if structured {
			if display.format == "yaml" {
				// JSON-quoted scalars keep colons and line breaks unambiguous in YAML.
				k, _ := json.Marshal(code)
				v, _ := json.Marshal(message)
				text := fmt.Sprintf("error:\n  code: %s\n  message: %s", k, v)
				if failure != nil {
					b, _ := json.Marshal(failure.details)
					text += "\n  details: " + string(b)
				}
				return errors.New(text)
			}
			b, _ := json.MarshalIndent(result{"error": detail}, "", "  ")
			return errors.New(string(b))
		}
		b, _ := json.Marshal(detail)
		return errors.New(string(b))
	}
	if out == nil {
		return nil
	}
	return printResult(stdout, opt, out)
}

type options struct {
	listOptions
	behavior        string
	noWait          bool
	refresh         bool
	agent           string
	stdin, remove   bool
	force           bool
	reset           bool
	workspace       map[string]string
	access          map[string]string
	setup           map[string]string
	literal         bool
	home, host, cmd string
	args            []string
	json            bool
	timeout         time.Duration
}

func parse(args []string) (options, error) {
	var timeouts []string
	o := options{access: map[string]string{}, setup: map[string]string{}}
	inlineHome := false
	for len(args) > 0 {
		a := args[0]
		args = args[1:]
		if len(o.args) > 0 && (o.args[0] == "schedule" || o.args[0] == "heartbeat") && a != "--home" && a != "--host" && a != "--timeout" && a != "--json" {
			o.args = append(o.args, a)
			continue
		}
		if len(o.args) > 0 && o.args[0] == "workspace" {
			key, value, inline := strings.Cut(a, "=")
			takesValue := workspaceValueFlag(key)
			if takesValue || key == "--background" || key == "--no-background" {
				if takesValue && !inline {
					if len(args) == 0 || strings.HasPrefix(args[0], "-") {
						return o, fmt.Errorf("INVALID_OPTIONS: %s requires a value", key)
					}
					value, args = args[0], args[1:]
				} else if !takesValue && inline {
					return o, fmt.Errorf("INVALID_OPTIONS: %s takes no value", key)
				}
				if o.workspace == nil {
					o.workspace = map[string]string{}
				}
				o.workspace[key] = value
				continue
			}
		}
		if key, value, ok := strings.Cut(a, "="); ok && (key == "--format" || key == "--home" || key == "--timeout") {
			inlineHome = inlineHome || key == "--home"
			a = key
			args = append([]string{value}, args...)
		}
		switch a {
		case "--cwd", "--workspace", "--profile", "--name", "--start", "--end":
			if len(o.args) == 0 || (o.args[0] != "terminal" && o.args[0] != "script" && !(o.args[0] == "worktree" && a == "--cwd")) || len(args) == 0 {
				return o, errors.New("INVALID_OPTIONS: invalid terminal option")
			}
			o.args = append(o.args, a, args[0])
			args = args[1:]
		case "--all", "--literal", "-l", "-S", "--scrollback", "--ansi":
			if len(o.args) == 0 || o.args[0] != "terminal" {
				return o, errors.New("INVALID_OPTIONS: unexpected terminal flag")
			}
			o.args = append(o.args, a)
		case "--account", "--add-device", "--expires", "--role":
			if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
				return o, errors.New("INVALID_OPTIONS: missing access option value")
			}
			o.access[a] = strings.TrimSpace(args[0])
			args = args[1:]
		case "--listen", "--port", "--voice", "--hostnames", "--allowed-hosts":
			if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
				return o, fmt.Errorf("INVALID_OPTIONS: %s requires a value", a)
			}
			o.setup[a] = args[0]
			args = args[1:]
		case "--relay", "--no-relay", "--no-mcp", "--foreground", "--no-inject-mcp", "--web-ui", "--no-web-ui", "--relay-use-tls":
			o.setup[a] = "true"
		case "--behavior":
			if len(args) == 0 || !slices.Contains([]string{"queue", "interrupt", "steer"}, args[0]) {
				return o, errors.New("INVALID_OPTIONS: expected steer, queue or interrupt")
			}
			o.behavior, args = args[0], args[1:]
		case "--no-wait":
			o.noWait = true
		case "--refresh":
			o.refresh = true
		case "--agent":
			if len(args) == 0 || args[0] == "" {
				return o, errors.New("INVALID_OPTIONS: --agent requires an id")
			}
			o.agent = args[0]
			args = args[1:]
		case "--stdin":
			o.stdin = true
		case "--remove":
			o.remove = true
		case "--force":
			o.force = true
		case "--reset":
			o.reset = true
		case "--string":
			o.literal = true
		case "--format", "-o":
			if len(args) == 0 {
				return o, errors.New("INVALID_FORMAT: expected table, json or yaml")
			}
			o.format, args = strings.ToLower(strings.TrimSpace(args[0])), args[1:]
			if o.format == "" {
				return o, errors.New("INVALID_FORMAT: empty format")
			}
		case "--quiet", "-q":
			o.quiet = true
		case "--no-headers":
			o.noHeaders = true
		case "--no-color":
			o.noColor = true
		case "--raw-json":
			o.raw = true
		case "--json":
			o.json = true
		case "--timeout":
			if len(args) == 0 {
				return o, errors.New("INVALID_TIMEOUT: expected seconds")
			}
			timeouts = append(timeouts, args[0])
			args = args[1:]
		case "--home", "--host":
			if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
				return o, fmt.Errorf("TARGET_INVALID: %s requires a non-empty value", a)
			}
			if a == "--host" {
				o.host = args[0]
			} else {
				if o.home != "" && o.home != args[0] {
					return o, errors.New("TARGET_AMBIGUOUS: Conflicting duplicate --home selectors.")
				}
				o.home = args[0]
			}
			args = args[1:]
		default:
			if strings.HasPrefix(a, "-") {
				return o, fmt.Errorf("INVALID_OPTIONS: unknown option %s", a)
			}
			o.args = append(o.args, a)
		}
	}
	nested := len(o.args) > 0 && o.args[0] == "daemon"
	if nested {
		o.args = o.args[1:]
	}
	if len(o.args) > 0 {
		o.cmd, o.args = o.args[0], o.args[1:]
	}
	if o.cmd == "wait" {
		o.cmd, o.args = "agent", append([]string{"wait"}, o.args...)
	}
	waiting := o.agentWait()
	for _, value := range timeouts {
		if waiting {
			o.timeout = parseWaitDuration(value)
			if o.timeout == 0 {
				return o, &commandFailure{"INVALID_TIMEOUT", "Invalid timeout value", "Use a positive duration such as 5m, 30s, 1h, 2h30m or 1d"}
			}
			continue
		}
		seconds, err := strconv.ParseFloat(value, 64)
		o.timeout = time.Duration(seconds * float64(time.Second))
		if err != nil || o.timeout <= 0 {
			return o, errors.New("INVALID_TIMEOUT: expected positive seconds")
		}
	}
	if waiting {
		if len(o.args) < 2 || strings.TrimSpace(o.args[1]) == "" {
			return o, &commandFailure{"MISSING_AGENT_ID", "Agent ID is required", "Usage: byspace agent wait <id>"}
		}
		if len(o.args) != 2 || o.noWait || o.behavior != "" || o.literal {
			return o, errors.New("INVALID_OPTIONS: expected agent wait <id> [--timeout <duration>]")
		}
	}
	if o.raw && !o.directoryList() {
		return o, errors.New("INVALID_OPTIONS: --raw-json requires project ls or workspace ls")
	}
	if (inlineHome || o.listOptions != (listOptions{})) && !o.directoryList() && !o.directoryMutation() && !waiting {
		return o, errors.New("INVALID_OPTIONS: output flags require a project or workspace command")
	}
	if len(o.workspace) > 0 && !(o.workspaceMutation() && o.args[0] == "create") {
		_, background := o.workspace["--background"]
		if !o.directoryList() || o.raw || !background || len(o.workspace) != 1 {
			return o, errors.New("INVALID_OPTIONS: invalid workspace options")
		}
	}
	if o.raw && (o.json || o.listOptions != (listOptions{raw: true})) {
		return o, errors.New("INVALID_OPTIONS: --raw-json cannot be combined with output flags")
	}
	if o.raw {
		o.json = true
	}
	if o.json && (o.directoryList() || o.directoryMutation() || waiting) {
		o.format = "json"
	}
	if o.format == "json" {
		o.json = true
	}
	switch o.format {
	case "", "table", "cli", "json", "yaml":
	default:
		return o, errors.New("INVALID_FORMAT: expected table, json or yaml")
	}
	if (o.noWait || o.behavior != "") && o.cmd != "agent" {
		return o, errors.New("INVALID_OPTIONS: expected agent command")
	}
	if (o.refresh || o.agent != "") && o.cmd != "usage" {
		return o, errors.New("INVALID_OPTIONS: usage option outside usage")
	}
	if len(o.access) > 0 && (o.cmd != "access" || len(o.args) != 1 || o.args[0] != "invite") {
		return o, errors.New("INVALID_OPTIONS: access options require access invite")
	}
	if (o.remove || o.stdin) && (o.cmd != "set-password" || (o.remove && o.stdin)) {
		return o, errors.New("INVALID_OPTIONS: use daemon set-password [--remove | --stdin]")
	}
	if o.force && o.cmd != "stop" && !(o.projectMutation() && o.args[0] == "delete") && !(o.workspaceMutation() && o.args[0] == "archive") {
		return o, errors.New("INVALID_OPTIONS: --force requires daemon stop, project delete or workspace archive")
	}
	if o.reset && !(o.directoryMutation() && o.args[0] == "rename") {
		return o, errors.New("INVALID_OPTIONS: --reset requires project or workspace rename")
	}
	if o.cmd == "run" && !nested {
		return o, errors.New("INVALID_OPTIONS: use byspace daemon run for foreground deployment")
	}
	if o.cmd != "onboard" && len(o.setup) > 0 {
		return o, errors.New("REMOVED_LAUNCH_OPTION: use byspace daemon config set or byspace daemon run")
	}
	if o.home == "" && o.host == "" {
		o.home = os.Getenv("BYSPACE_HOME")
		if o.cmd != "config" && o.cmd != "onboard" && o.cmd != "start" && o.cmd != "run" {
			o.host = os.Getenv("BYSPACE_HOST")
		}
	}
	if o.host != "" {
		if o.home != "" {
			return o, errors.New("TARGET_AMBIGUOUS: Choose either --home or --host, not both")
		}
		if o.cmd == "project" && len(o.args) == 1 && o.args[0] == "create" {
			return o, errors.New("MISSING_PATH: Project path is required when targeting a daemon explicitly")
		}
		return o, errors.New("LOCAL_OPERATION: use --home for local lifecycle management")
	}
	if o.home == "" {
		root, err := os.UserHomeDir()
		if err != nil {
			return o, err
		}
		o.home = filepath.Join(root, ".byspace")
	}
	if o.timeout == 0 && !waiting {
		o.timeout = 15 * time.Second
		if o.cmd == "start" || o.cmd == "onboard" || o.cmd == "restart" || (o.cmd == "agent" && len(o.args) > 0 && o.args[0] == "send" && !o.noWait) {
			o.timeout = 10 * time.Minute
		}
	}
	home, err := local.Home(o.home)
	o.home = home
	return o, err
}

func run(ctx context.Context, o options, stdout io.Writer) (result, error) {
	if o.agentWait() {
		return agentCommand(ctx, o)
	}
	if o.cmd == "run" && len(o.args) == 0 {
		if err := config.Ensure(o.home); err != nil {
			return nil, err
		}
		probe, cancel := context.WithTimeout(ctx, o.timeout)
		defer cancel()
		current, err := daemon.Status(probe, o.home)
		if err != nil {
			return nil, err
		}
		if current["localDaemon"] == "running" {
			return result{"action": "already_running", "pid": current["pid"]}, nil
		}
		if err := daemon.Supervise(ctx, o.home, true, stdout); err != nil {
			return nil, err
		}
		return result{"action": "exited", "pid": os.Getpid()}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	if o.cmd == "schedule" || o.cmd == "heartbeat" {
		return scheduleCommand(ctx, o)
	}
	if o.cmd == "host" && len(o.args) > 0 {
		return sessionCommand(ctx, o, result{"type": "hosts.local.request", "requestId": "local-host", "hostArgs": o.args})
	}
	if o.cmd == "script" {
		return runScript(ctx, o)
	}
	if o.cmd == "terminal" {
		return runTerminal(ctx, o)
	}
	if o.cmd == "agent" && len(o.args) == 1 && o.args[0] == "ls" {
		return daemon.Access(ctx, o.home, daemon.AccessRequest{Type: "fetch_agents_request"})
	}
	if o.cmd == "agent" && len(o.args) == 2 && o.args[0] == "inspect" {
		return daemon.Access(ctx, o.home, daemon.AccessRequest{Type: "fetch_agent_request", AgentID: o.args[1]})
	}
	if o.cmd == "agent" && len(o.args) == 2 && o.args[0] == "logs" {
		return daemon.Access(ctx, o.home, daemon.AccessRequest{Type: "fetch_agent_timeline_request", AgentID: o.args[1]})
	}
	if o.cmd == "agent" {
		return agentCommand(ctx, o)
	}
	if o.cmd == "provider" || o.cmd == "worktree" {
		return localQuery(ctx, o)
	}
	if o.projectMutation() {
		return projectCommand(ctx, o)
	}
	if o.workspaceMutation() {
		return workspaceCommand(ctx, o)
	}
	if o.directoryList() && !o.raw {
		return readDirectoryList(ctx, o, daemon.Access)
	}
	if o.cmd == "workspace" && len(o.args) == 1 && o.args[0] == "ls" {
		return daemon.Access(ctx, o.home, daemon.AccessRequest{Type: "fetch_workspaces_request"})
	}
	if o.cmd == "project" && len(o.args) == 1 && o.args[0] == "ls" {
		return daemon.Access(ctx, o.home, daemon.AccessRequest{Type: "project.list.request"})
	}
	if o.cmd == "usage" {
		return listUsage(ctx, o)
	}
	if o.cmd == "access" {
		return access(ctx, o)
	}
	if o.cmd != "config" && len(o.args) > 0 {
		return nil, errors.New("INVALID_OPTIONS: unexpected arguments")
	}
	switch o.cmd {
	case "set-password":
		return setPassword(ctx, o)
	case "onboard":
		return onboard(ctx, o, stdout)
	case "health":
		status, err := daemon.Status(ctx, o.home)
		if err != nil {
			return nil, err
		}
		if status["localDaemon"] != "running" || status["connectedDaemon"] != "reachable" {
			return nil, errors.New("UNHEALTHY: daemon is not running")
		}
		return result{"status": "ok"}, nil
	case "status":
		return daemon.Status(ctx, o.home)
	case "start":
		return daemon.Start(ctx, o.home)
	case "restart":
		return daemon.Restart(ctx, o.home)
	case "reload":
		return daemon.Reload(ctx, o.home, false)
	case "stop":
		return daemon.Stop(ctx, o.home, o.force)
	case "config":
		if len(o.args) == 2 && o.args[0] == "unset" {
			if err := config.Edit(o.home, func(doc config.Document) error { return doc.Set(o.args[1], nil, true) }); err != nil {
				return nil, err
			}
			return daemon.Reload(ctx, o.home, true)
		}
		if len(o.args) == 3 && o.args[0] == "set" {
			raw := o.args[2]
			var v any
			if o.literal || json.Unmarshal([]byte(raw), &v) != nil {
				v = raw
			}
			if err := config.Edit(o.home, func(doc config.Document) error { return doc.Set(o.args[1], v, false) }); err != nil {
				return nil, err
			}
			return daemon.Reload(ctx, o.home, true)
		}
		doc, err := config.Read(o.home)
		if err != nil {
			return nil, err
		}
		if len(o.args) >= 1 && len(o.args) <= 2 && o.args[0] == "get" {
			key := ""
			if len(o.args) > 1 {
				key = o.args[1]
			}
			v, set := doc.Get(key)
			data := result{"source": "configured", "path": nil, "set": set}
			if key != "" {
				data["path"] = key
			}
			if set {
				data["value"] = config.Redact(key, v)
			}
			return data, nil
		}
	}
	return nil, errors.New("INVALID_OPTIONS: invalid BySpace command or arguments")
}
