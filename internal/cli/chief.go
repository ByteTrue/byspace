package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/store"
)

const chiefUsageText = `byspace chief — manage Chief personal assistant, cron reminders, heartbeat, and memory

Usage:
  byspace chief status [--addr <host:port>] [--json]
  byspace chief inbox [--addr <host:port>] [--json]
  byspace chief inbox ack <batch-id> [--addr <host:port>] [--json]   close one manually reconciled review without replay
  byspace chief adopt [--json] <agent-id>   follow an existing Agent from the main Chief without changing its parent
  byspace chief cron <list|add|edit|delete|enable|disable|mute|unmute> [options]
  byspace chief config <get|set> [options]
  byspace chief heartbeat <status|run|pause|resume> [options]
  byspace chief handoff [--instructions <text>] [--session-key <key>] [--json]
  byspace chief dream <status|run|log|restore|prompt> [options]
  byspace chief memory <show|sync> [options]
  byspace chief skills [--all] [--session-key <key>]
  byspace chief commands [--session-key <key>]
  byspace chief session <list|main|switch|archive|unarchive|handoff> [options]

Cron subcommands:
  cron list                      list scheduled cron/reminder jobs
  cron add --prompt <text> (--cron <expr> | --at <RFC3339> | --after <duration>) [--desc <text>] [--session <key>] [--mute]
                                 create a recurring cron job or one-shot reminder (default session: main)
  cron edit (update) <id> [--cron <expr> | --at <RFC3339> | --after <duration>] [--prompt <text>] [--desc <text>] [--session <key>] [--mute[=false]]
                                 change a cron job in place (schedule, prompt, description, session, mute)
  cron delete (del|rm) <id>      remove a cron job
  cron enable <id>               enable a cron job
  cron disable <id>              disable a cron job
  cron mute <id>                 mute Telegram notification for a cron job
  cron unmute <id>               unmute Telegram notification for a cron job

Heartbeat subcommands:
  heartbeat status               show HEARTBEAT.md active tasks and scheduler status
  heartbeat run (trigger)        immediately trigger a heartbeat check on the daemon
  heartbeat pause                pause periodic heartbeat checks
  heartbeat resume               resume periodic heartbeat checks

Dream subcommands:
  dream status                   show Dream memory consolidation status
  dream run (force)              immediately run Dream memory consolidation on the daemon
  dream log [sha]                list recent Dream memory commits, or show one commit
  dream restore <sha>            undo the memory changes of one Dream commit
  dream prompt [init]            show the Dream prompt, or write the bundled prompt to prompts/dream.md

Config subcommands:
  config get [key]               print the effective Chief settings, or one of them
  config set <key> <value>       change one Chief setting through the daemon

Memory subcommands:
  memory show                    print $BYSPACE_HOME/chief/memory/MEMORY.md
  memory sync (reload)           sync SOUL.md, USER.md, and MEMORY.md into AGENTS.md

Common flags:
  --addr <host:port>             daemon address (default BYSPACE_HOST or local daemon)
  --home <dir>                   BySpace home directory (default $BYSPACE_HOME)
  --json                         output JSON
`

const (
	chiefReadTimeout  = 15 * time.Second
	chiefWriteTimeout = 2 * time.Minute
)

var dialChiefWS = dialDaemonWS

func resolveChiefHome(explicitHome string) string {
	h := strings.TrimSpace(explicitHome)
	if h == "" {
		resolved, _ := home.Resolve("")
		h = resolved
	}
	return h
}

// resolveChiefWorkspaceDir is the Chief workspace the CLI acts on: the one the daemon is
// configured with (chief.workspace), or the default home workspace when that is unset. Reading the
// home config is enough — the daemon does not have to be running.
func resolveChiefWorkspaceDir(explicitHome string) string {
	home := resolveChiefHome(explicitHome)
	cfg := chief.ParseConfigAny(store.New(home).LoadDaemonConfig()["chief"])
	if strings.TrimSpace(cfg.Workspace) != "" {
		return cfg.Workspace
	}
	return filepath.Join(home, store.HomeWorkspaceDirName)
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, _ := m[key].(string)
	return strings.TrimSpace(v)
}

func runChiefCmd(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return runChiefStatusCmd(nil, stdout)
	}
	group := args[0]
	rest := args[1:]
	if len(args) > 1 && (args[1] == "-h" || args[1] == "--help") {
		fmt.Fprint(stdout, chiefUsageText)
		return nil
	}
	switch group {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, chiefUsageText)
		return nil
	case "adopt":
		return runChiefAdopt(rest, stdout)
	case "status":
		return runChiefStatusCmd(rest, stdout)
	case "cron":
		return runChiefCronCmd(rest, stdout)
	case "config":
		return runChiefConfigCmd(rest, stdout)
	case "heartbeat":
		return runChiefHeartbeatCmd(rest, stdout)
	case "handoff":
		return runChiefHandoffCmd(rest, stdout)
	case "dream":
		return runChiefDreamCmd(rest, stdout)
	case "memory":
		return runChiefMemoryCmd(rest, stdout)
	case "inbox":
		return runChiefInboxCmd(rest, stdout)
	case "skills":
		return runChiefInventoryCmd(rest, stdout, true)
	case "commands":
		return runChiefInventoryCmd(rest, stdout, false)
	case "session", "sessions":
		return runChiefSessionCmd(rest, stdout)
	case "reload":
		return runChiefReloadCmd(rest, stdout)
	default:
		return fmt.Errorf("unknown chief subcommand %q\n\n%s", group, chiefUsageText)
	}
}

func runChiefAdopt(args []string, stdout io.Writer) error {
	c := newAgentCommand("chief adopt", stdout)
	return c.run(args, chiefReadTimeout, func(ctx context.Context, ws *websocket.Conn) error {
		chiefID := strings.TrimSpace(os.Getenv("BYSPACE_AGENT_ID"))
		if chiefID == "" {
			return errors.New("run adopt from the main Chief session")
		}
		resp, err := c.request(ctx, ws, map[string]any{
			"type":   "update_agent_request",
			"labels": map[string]string{agentlabels.ChiefFollowAgentIDLabel: chiefID},
		}, "update_agent_response")
		if err != nil {
			return err
		}
		if resp["accepted"] != true {
			return errors.New("adoption was not accepted")
		}
		c.result["chiefAgentId"] = chiefID
		if !c.json {
			fmt.Fprintf(stdout, "Chief is following %s\n", c.id)
		}
		return nil
	})
}

func runChiefStatusCmd(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("chief status", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseInterspersedChiefFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, chiefUsageText)
			return nil
		}
		return err
	}
	req := map[string]any{
		"type":      "chief.get_status.request",
		"requestId": "cli_chief_get_status",
	}
	resp, err := doChiefRPC(*addr, chiefReadTimeout, req, "chief.get_status.response")
	if err != nil {
		return err
	}
	if errMsg, _ := resp["error"].(string); strings.TrimSpace(errMsg) != "" {
		return errors.New(errMsg)
	}
	status, _ := resp["status"].(map[string]any)
	if *asJSON {
		return writeJSON(stdout, status)
	}
	if status == nil {
		fmt.Fprintln(stdout, "Chief status unavailable.")
		return nil
	}
	fmt.Fprintf(stdout, "Chief Status:\n")
	fmt.Fprintf(stdout, "  Provider:      %s\n", stringField(status, "provider"))
	fmt.Fprintf(stdout, "  Model:         %s\n", firstNonEmpty(stringField(status, "model"), "(default)"))
	fmt.Fprintf(stdout, "  Thinking:      %s\n", firstNonEmpty(stringField(status, "thinking"), "(default)"))
	fmt.Fprintf(stdout, "  Main Agent ID: %s\n", firstNonEmpty(stringField(status, "mainAgentId"), "(none)"))
	fmt.Fprintf(stdout, "  Workspace:     %s\n", stringField(status, "workspaceDir"))
	if tg, ok := status["telegram"].(map[string]any); ok && tg != nil {
		enabled, _ := tg["enabled"].(bool)
		connected, _ := tg["connected"].(bool)
		botUser := stringField(tg, "botUsername")
		fmt.Fprintf(stdout, "  Telegram:      enabled=%v connected=%v bot=%s\n", enabled, connected, firstNonEmpty(botUser, "(none)"))
	}
	return nil
}

func runChiefHandoffCmd(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("chief handoff", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address")
	instructions := fs.String("instructions", "", "optional handoff summary instructions")
	sessionKey := fs.String("session-key", "", "Chief platform session key")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseInterspersedChiefFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, chiefUsageText)
			return nil
		}
		return err
	}
	req := map[string]any{
		"type":      "chief.trigger.request",
		"requestId": "cli_chief_handoff",
		"action":    "handoff",
		"wait":      true,
	}
	if text := strings.TrimSpace(*instructions); text != "" {
		req["instructions"] = text
	}
	if key := strings.TrimSpace(*sessionKey); key != "" {
		req["sessionKey"] = key
	}
	resp, err := doChiefRPC(*addr, 5*time.Minute, req, "chief.trigger.response")
	if err != nil {
		return err
	}
	if message := stringField(resp, "error"); message != "" {
		return errors.New(message)
	}
	if accepted, ok := resp["accepted"].(bool); ok && !accepted {
		return errors.New("handoff was not accepted")
	}
	if *asJSON {
		return writeJSON(stdout, resp)
	}
	if message := stringField(resp, "message"); message != "" {
		fmt.Fprintln(stdout, message)
	} else {
		fmt.Fprintln(stdout, "Session handed off to a fresh session.")
	}
	return nil
}

func runChiefCronCmd(args []string, stdout io.Writer) error {
	sub := "list"
	var rest []string
	if len(args) > 0 {
		sub = args[0]
		rest = args[1:]
	}
	fs := flag.NewFlagSet("chief cron", flag.ContinueOnError)
	homeFlag := fs.String("home", "", "BySpace home directory")
	asJSON := fs.Bool("json", false, "output JSON")
	exprFlag := fs.String("cron", "", "5-field cron expression")
	atFlag := fs.String("at", "", "RFC3339 timestamp for one-shot reminder")
	afterFlag := fs.String("after", "", "duration from now (e.g. 10m, 2h) for one-shot reminder")
	promptFlag := fs.String("prompt", "", "prompt to execute")
	descFlag := fs.String("desc", "", "description")
	sessionFlag := fs.String("session", "", "target session key (default: main)")
	muteFlag := fs.Bool("mute", false, "mute Telegram notification")

	if err := parseInterspersedChiefFlags(fs, rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, chiefUsageText)
			return nil
		}
		return err
	}

	wsDir := resolveChiefWorkspaceDir(*homeFlag)
	_, _ = chief.EnsureWorkspace(wsDir)
	cs, err := chief.NewCronStore(wsDir)
	if err != nil {
		return err
	}
	chiefCfg := chief.ParseConfigAny(store.New(resolveChiefHome(*homeFlag)).LoadDaemonConfig()["chief"])

	switch sub {
	case "list", "ls":
		jobs := cs.List()
		if *asJSON {
			return writeJSON(stdout, jobs)
		}
		if len(jobs) == 0 {
			fmt.Fprintln(stdout, "No cron jobs.")
			return nil
		}
		for _, j := range jobs {
			spec := j.CronExpr
			if spec == "" {
				spec = "at " + j.RunAt
			}
			session := chief.ResolveCronSessionKey(j.SessionKey, chiefCfg.Telegram)
			fmt.Fprintf(stdout, "ID: %s | Spec: %s | Enabled: %v | Mute: %v | Session: %s | Desc: %s | Prompt: %s",
				j.ID, spec, j.Enabled, j.Mute, session, j.Description, j.Prompt)
			if errText := strings.TrimSpace(j.LastError); errText != "" {
				fmt.Fprintf(stdout, " | Error: %s", errText)
			}
			fmt.Fprintln(stdout)
		}
		return nil

	case "add", "create":
		prompt := strings.TrimSpace(*promptFlag)
		if prompt == "" && len(fs.Args()) > 0 {
			prompt = strings.TrimSpace(strings.Join(fs.Args(), " "))
		}
		if prompt == "" {
			return errors.New("--prompt is required")
		}
		cronExpr, runAt, err := resolveCronSchedule(*exprFlag, *atFlag, *afterFlag, chiefCfg.Location())
		if err != nil {
			return err
		}
		if cronExpr == "" && runAt == "" {
			return errors.New("one of --cron, --at, or --after is required")
		}
		sessionKey := strings.TrimSpace(*sessionFlag)
		if sessionKey == "" {
			sessionKey = chief.MainSessionKey
		}
		job := &chief.CronJob{
			CronExpr:    cronExpr,
			RunAt:       runAt,
			Prompt:      prompt,
			Description: strings.TrimSpace(*descFlag),
			SessionKey:  sessionKey,
			Enabled:     true,
			Mute:        *muteFlag,
		}
		if err := cs.Add(job); err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(stdout, job)
		}
		spec := job.CronExpr
		if spec == "" {
			spec = "at " + job.RunAt
		}
		fmt.Fprintf(stdout, "Created cron job %s (%s)\n", job.ID, spec)
		return nil

	case "edit", "update":
		pos := fs.Args()
		if len(pos) == 0 {
			return errors.New("usage: byspace chief cron edit <id> [--cron|--at|--after] [--prompt] [--desc] [--session] [--mute[=false]]")
		}
		visited := map[string]bool{}
		fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
		var patch chief.CronJobPatch
		if visited["cron"] || visited["at"] || visited["after"] {
			cronExpr, runAt, err := resolveCronSchedule(*exprFlag, *atFlag, *afterFlag, chiefCfg.Location())
			if err != nil {
				return err
			}
			if cronExpr == "" && runAt == "" {
				return errors.New("one of --cron, --at, or --after must be non-empty")
			}
			patch.CronExpr = &cronExpr
			patch.RunAt = &runAt
		}
		if visited["prompt"] {
			prompt := strings.TrimSpace(*promptFlag)
			if prompt == "" {
				return errors.New("--prompt cannot be empty")
			}
			patch.Prompt = &prompt
		}
		if visited["desc"] {
			desc := strings.TrimSpace(*descFlag)
			patch.Description = &desc
		}
		if visited["session"] {
			session := strings.TrimSpace(*sessionFlag)
			if session == "" {
				return errors.New("--session cannot be empty")
			}
			patch.SessionKey = &session
		}
		if visited["mute"] {
			mute := *muteFlag
			patch.Mute = &mute
		}
		if patch.CronExpr == nil && patch.RunAt == nil && patch.Prompt == nil && patch.Description == nil && patch.SessionKey == nil && patch.Mute == nil {
			return errors.New("at least one field to edit is required (use --cron, --at, --after, --prompt, --desc, --session, or --mute)")
		}
		updated, found, err := cs.Update(pos[0], patch)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("cron job %s not found", pos[0])
		}
		if *asJSON {
			return writeJSON(stdout, updated)
		}
		spec := updated.CronExpr
		if spec == "" {
			spec = "at " + updated.RunAt
		}
		fmt.Fprintf(stdout, "Updated cron job %s (%s)\n", updated.ID, spec)
		return nil

	case "del", "delete", "rm":
		pos := fs.Args()
		if len(pos) == 0 {
			return errors.New("usage: byspace chief cron delete <id>")
		}
		if !cs.Delete(pos[0]) {
			return fmt.Errorf("cron job %s not found", pos[0])
		}
		fmt.Fprintf(stdout, "Deleted cron job %s\n", pos[0])
		return nil

	case "enable":
		pos := fs.Args()
		if len(pos) == 0 {
			return errors.New("usage: byspace chief cron enable <id>")
		}
		if !cs.SetEnabled(pos[0], true) {
			return fmt.Errorf("cron job %s not found", pos[0])
		}
		fmt.Fprintf(stdout, "Enabled cron job %s\n", pos[0])
		return nil

	case "disable":
		pos := fs.Args()
		if len(pos) == 0 {
			return errors.New("usage: byspace chief cron disable <id>")
		}
		if !cs.SetEnabled(pos[0], false) {
			return fmt.Errorf("cron job %s not found", pos[0])
		}
		fmt.Fprintf(stdout, "Disabled cron job %s\n", pos[0])
		return nil

	case "mute":
		pos := fs.Args()
		if len(pos) == 0 {
			return errors.New("usage: byspace chief cron mute <id>")
		}
		if !cs.SetMute(pos[0], true) {
			return fmt.Errorf("cron job %s not found", pos[0])
		}
		fmt.Fprintf(stdout, "Muted cron job %s\n", pos[0])
		return nil

	case "unmute":
		pos := fs.Args()
		if len(pos) == 0 {
			return errors.New("usage: byspace chief cron unmute <id>")
		}
		if !cs.SetMute(pos[0], false) {
			return fmt.Errorf("cron job %s not found", pos[0])
		}
		fmt.Fprintf(stdout, "Unmuted cron job %s\n", pos[0])
		return nil

	default:
		return fmt.Errorf("unknown chief cron subcommand %q", sub)
	}
}

func runChiefHeartbeatCmd(args []string, stdout io.Writer) error {
	sub := "status"
	var rest []string
	if len(args) > 0 {
		sub = args[0]
		rest = args[1:]
	}
	fs := flag.NewFlagSet("chief heartbeat", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address")
	homeFlag := fs.String("home", "", "BySpace home directory")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseInterspersedChiefFlags(fs, rest); err != nil {
		return err
	}

	switch sub {
	case "status":
		wsDir := resolveChiefWorkspaceDir(*homeFlag)
		_, _ = chief.EnsureWorkspace(wsDir)
		data, err := os.ReadFile(filepath.Join(wsDir, "HEARTBEAT.md"))
		if err != nil {
			return err
		}
		has, tasks := chief.HeartbeatHasActiveTasks(string(data))
		if *asJSON {
			return writeJSON(stdout, map[string]any{"hasActiveTasks": has, "activeTasks": tasks})
		}
		fmt.Fprintf(stdout, "Heartbeat has_active_tasks=%v\n", has)
		if has {
			fmt.Fprintf(stdout, "Active tasks:\n%s\n", tasks)
		}
		return nil
	case "run", "trigger":
		return doChiefTriggerCLI(*addr, "heartbeat", true, *asJSON, stdout)
	case "pause":
		return doChiefTriggerCLI(*addr, "heartbeat_pause", false, *asJSON, stdout)
	case "resume":
		return doChiefTriggerCLI(*addr, "heartbeat_resume", false, *asJSON, stdout)
	default:
		return fmt.Errorf("unknown chief heartbeat subcommand %q (expected status|run|pause|resume)", sub)
	}
}

func runChiefDreamCmd(args []string, stdout io.Writer) error {
	sub := "status"
	var rest []string
	if len(args) > 0 {
		sub = args[0]
		rest = args[1:]
	}
	fs := flag.NewFlagSet("chief dream", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address")
	homeFlag := fs.String("home", "", "BySpace home directory")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseInterspersedChiefFlags(fs, rest); err != nil {
		return err
	}

	switch sub {
	case "status":
		wsDir := resolveChiefWorkspaceDir(*homeFlag)
		_, _ = chief.EnsureWorkspace(wsDir)
		chiefCfg := chief.DefaultConfig()
		ds := chief.NewDreamScheduler(wsDir, chiefCfg.Dream, chiefCfg.Location(), nil)
		st := ds.Status()
		if *asJSON {
			return writeJSON(stdout, st)
		}
		fmt.Fprintln(stdout, ds.StatusText())
		return nil
	case "run", "force":
		return doChiefTriggerRequestCLI(*addr, "dream", true, true, 6*time.Minute, *asJSON, stdout)
	case "log":
		return runChiefDreamLogCmd(resolveChiefWorkspaceDir(*homeFlag), fs.Args(), *asJSON, stdout)
	case "restore":
		return runChiefDreamRestoreCmd(resolveChiefWorkspaceDir(*homeFlag), *addr, fs.Args(), *asJSON, stdout)
	case "prompt":
		return runChiefDreamPromptCmd(resolveChiefWorkspaceDir(*homeFlag), fs.Args(), *asJSON, stdout)
	default:
		return fmt.Errorf("unknown chief dream subcommand %q (expected status|run|log|restore|prompt)", sub)
	}
}

func runChiefMemoryCmd(args []string, stdout io.Writer) error {
	sub := "show"
	var rest []string
	if len(args) > 0 {
		sub = args[0]
		rest = args[1:]
	}
	fs := flag.NewFlagSet("chief memory", flag.ContinueOnError)
	homeFlag := fs.String("home", "", "BySpace home directory")
	if err := parseInterspersedChiefFlags(fs, rest); err != nil {
		return err
	}
	wsDir := resolveChiefWorkspaceDir(*homeFlag)
	contextChanged, err := chief.EnsureWorkspace(wsDir)
	if err != nil {
		return err
	}
	switch sub {
	case "show":
		data, err := os.ReadFile(filepath.Join(wsDir, "memory", "MEMORY.md"))
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, string(data))
		return nil
	case "sync", "reload":
		if contextChanged {
			fmt.Fprintln(stdout, "✓ Synced the workspace context into AGENTS.md")
		} else {
			fmt.Fprintln(stdout, "✓ Workspace context in AGENTS.md is already up to date")
		}
		return nil
	default:
		return fmt.Errorf("unknown chief memory subcommand %q (expected show|sync)", sub)
	}
}

func doChiefTriggerCLI(addr, action string, force, asJSON bool, stdout io.Writer) error {
	return doChiefTriggerRequestCLI(addr, action, force, false, chiefWriteTimeout, asJSON, stdout)
}

func doChiefTriggerRequestCLI(addr, action string, force, wait bool, timeout time.Duration, asJSON bool, stdout io.Writer) error {
	req := map[string]any{
		"type":      "chief.trigger.request",
		"requestId": "cli_chief_trigger_" + action,
		"action":    action,
		"force":     force,
	}
	if wait {
		req["wait"] = true
	}
	resp, err := doChiefRPC(addr, timeout, req, "chief.trigger.response")
	if err != nil {
		return err
	}
	if errMsg, _ := resp["error"].(string); strings.TrimSpace(errMsg) != "" {
		return errors.New(errMsg)
	}
	if asJSON {
		return writeJSON(stdout, resp)
	}
	msg := stringField(resp, "message")
	if msg == "" {
		msg = "Triggered " + action
	}
	fmt.Fprintln(stdout, msg)
	return nil
}

func doChiefRPC(addr string, timeout time.Duration, req map[string]any, wantRespType string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	ws, err := dialChiefWS(ctx, addr)
	if err != nil {
		return nil, err
	}
	defer ws.CloseNow()

	if err := sendSessionReq(ctx, ws, req); err != nil {
		return nil, err
	}
	return waitSessionResp(ctx, ws, wantRespType, "")
}

func resolveCronSchedule(exprRaw, atRaw, afterRaw string, loc *time.Location) (string, string, error) {
	expr := strings.TrimSpace(exprRaw)
	at := strings.TrimSpace(atRaw)
	after := strings.TrimSpace(afterRaw)
	if expr != "" && (at != "" || after != "") {
		return "", "", errors.New("cannot combine --cron with --at or --after")
	}
	if at != "" && after != "" {
		return "", "", errors.New("cannot combine --at with --after")
	}
	if expr != "" {
		if err := chief.ValidateCronExpr(expr); err != nil {
			return "", "", fmt.Errorf("invalid --cron: %w", err)
		}
	}
	runAt := ""
	if at != "" {
		parsedAt, err := chief.ParseAtTime(at, loc)
		if err != nil {
			return "", "", fmt.Errorf("invalid --at time %q: %w", at, err)
		}
		runAt = parsedAt.Format(time.RFC3339)
	} else if after != "" {
		d, err := time.ParseDuration(after)
		if err != nil {
			return "", "", fmt.Errorf("invalid --after duration %q: %w", after, err)
		}
		runAt = time.Now().Add(d).Format(time.RFC3339)
	}
	return expr, runAt, nil
}

func parseInterspersedChiefFlags(fs *flag.FlagSet, args []string) error {
	fs.SetOutput(io.Discard)
	flagArgs := make([]string, 0, len(args))
	posArgs := make([]string, 0, len(args))
	sawDoubleDash := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			sawDoubleDash = true
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" || isNegativeNumberArg(arg) {
			posArgs = append(posArgs, arg)
			continue
		}
		flagArgs = append(flagArgs, arg)
		trimmed := strings.TrimLeft(arg, "-")
		if strings.ContainsRune(trimmed, '=') {
			continue
		}
		f := fs.Lookup(trimmed)
		if f == nil {
			continue
		}
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			continue
		}
		if i+1 < len(args) {
			i++
			flagArgs = append(flagArgs, args[i])
		}
	}

	reordered := make([]string, 0, len(flagArgs)+len(posArgs)+1)
	reordered = append(reordered, flagArgs...)
	if sawDoubleDash {
		reordered = append(reordered, "--")
	}
	reordered = append(reordered, posArgs...)
	return fs.Parse(reordered)
}

// isNegativeNumberArg reports whether arg is a negative number. No chief flag is named like one,
// so it is a value — `config set dream.intervalHours -1` must reach the daemon, which is the one
// that judges it — and not an unknown flag.
func isNegativeNumberArg(arg string) bool {
	if !strings.HasPrefix(arg, "-") {
		return false
	}
	_, err := strconv.ParseFloat(arg, 64)
	return err == nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
