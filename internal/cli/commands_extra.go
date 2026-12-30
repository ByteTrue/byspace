package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	duration "github.com/ByteTrue/byspace/internal/cadence"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/store"
	"golang.org/x/term"
)

// runHeartbeatCmd runs `byspace heartbeat` and `byspace schedule`, which share their subcommands.
// They differ in what `create` targets, as in the Node CLI: a heartbeat prompts the agent that
// creates it (the agent the command runs in), a schedule starts a new agent each run.
func runHeartbeatCmd(cmd string, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: byspace heartbeat <create|list|delete> [options]")
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "create":
		fs := flag.NewFlagSet("heartbeat create", flag.ContinueOnError)
		addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
		cronExpr := fs.String("cron", "", "cron expression (e.g. */10 * * * *)")
		every := fs.String("every", "1m", "interval: 90s / 15m / 2h / 1d, or a bare number of minutes")
		tz := fs.String("timezone", "UTC", "cron timezone")
		name := fs.String("name", "", "schedule name")
		maxRuns := fs.Int("max-runs", 0, "optional maximum number of runs")
		cwd := fs.String("cwd", "", "working directory for target agent")
		defaultAgentID := ""
		if cmd == "heartbeat" {
			defaultAgentID = os.Getenv("BYSPACE_AGENT_ID")
		}
		agentID := fs.String("agent-id", defaultAgentID, "existing target agent ID")
		// The Node CLI's --target: new-agent (the default for a schedule), self (the agent this runs
		// in), or an agent id.
		targetFlag := fs.String("target", "", "new-agent, self, or an agent ID")
		// The flags the node CLI has on `schedule create`. --prompt is an alternative to the
		// positional argument for a script that would rather not quote a long text; --run-now is
		// how a user checks a new schedule without waiting for the first tick.
		promptFlag := fs.String("prompt", "", "prompt text (instead of the positional argument)")
		runNow := fs.Bool("run-now", false, "run once immediately after creating")
		expiresIn := fs.String("expires-in", "", "stop scheduling after this duration (e.g. 7d)")
		targetProvider := fs.String("provider", "", "provider (or provider/model) for a new target agent")
		targetModel := fs.String("model", "", "model for a new target agent")
		targetMode := fs.String("mode", "", "mode for a new target agent")
		targetThinking := fs.String("thinking", "", "thinking level for a new target agent")
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		prompt := strings.TrimSpace(*promptFlag)
		if prompt == "" {
			prompt = strings.TrimSpace(strings.Join(fs.Args(), " "))
		}
		if prompt == "" {
			return errors.New("usage: byspace heartbeat create [options] <prompt>")
		}

		var cadence map[string]any
		if strings.TrimSpace(*cronExpr) != "" {
			cadence = map[string]any{
				"type":       "cron",
				"expression": strings.TrimSpace(*cronExpr),
				"timezone":   *tz,
			}
		} else {
			// `--every` takes a human duration. Converting through the shared cadence parser means
			// a value five-field cron cannot express is refused here rather than becoming a
			// schedule that fires at the wrong times.
			interval, intervalErr := duration.ParseDuration(*every)
			if intervalErr != nil {
				return intervalErr
			}
			if _, cronErr := duration.EveryMsToFiveFieldCron(interval.Milliseconds()); cronErr != nil {
				return fmt.Errorf("%s: %w; use --cron for calendar schedules", *every, cronErr)
			}
			cadence = map[string]any{
				"type":    "every",
				"everyMs": interval.Milliseconds(),
			}
		}

		switch targetValue := strings.TrimSpace(*targetFlag); targetValue {
		case "":
		case "new-agent":
			*agentID = ""
		case "self":
			*agentID = os.Getenv("BYSPACE_AGENT_ID")
			if strings.TrimSpace(*agentID) == "" {
				return errors.New("--target self requires running inside a BySpace agent")
			}
		default:
			*agentID = targetValue
		}
		if strings.TrimSpace(*agentID) != "" && (strings.TrimSpace(*targetProvider) != "" || strings.TrimSpace(*targetMode) != "" || strings.TrimSpace(*targetThinking) != "") {
			return errors.New("--provider/--mode/--thinking can only be used with a new-agent target")
		}

		var target map[string]any
		if cmd == "heartbeat" && strings.TrimSpace(*agentID) == "" {
			return errors.New("heartbeat commands must run inside a BySpace agent (or pass --agent-id); use `byspace schedule create` to start a new agent on a cadence")
		}
		if strings.TrimSpace(*agentID) != "" {
			target = map[string]any{
				"type":    "agent",
				"agentId": strings.TrimSpace(*agentID),
			}
		} else {
			workCwd := *cwd
			if flagWasSet(fs, "cwd") && strings.TrimSpace(workCwd) == "" {
				return errors.New("--cwd cannot be empty")
			}
			if workCwd == "" {
				workCwd = "."
			}
			workCwd, cwdErr := resolveCallerPath(workCwd)
			if cwdErr != nil {
				return cwdErr
			}
			// The provider is required, as in the Node CLI: a schedule's runs start that provider,
			// and the daemon refuses a new-agent target without one.
			provider, model, providerErr := resolveProviderAndModel(*targetProvider, *targetModel)
			if providerErr != nil {
				return providerErr
			}
			newAgentConfig := map[string]any{"cwd": workCwd, "provider": provider}
			if model != "" {
				newAgentConfig["model"] = model
			}
			if strings.TrimSpace(*targetMode) != "" {
				newAgentConfig["modeId"] = strings.TrimSpace(*targetMode)
			}
			if strings.TrimSpace(*targetThinking) != "" {
				newAgentConfig["thinkingOptionId"] = strings.TrimSpace(*targetThinking)
			}
			target = map[string]any{"type": "new-agent", "config": newAgentConfig}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ws, err := dialDaemonWS(ctx, *addr)
		if err != nil {
			return err
		}
		defer ws.CloseNow()

		reqMsg := map[string]any{
			"type":      "schedule.create.request",
			"requestId": "req_hb_create",
			"prompt":    prompt,
			"cadence":   cadence,
			"target":    target,
		}
		if strings.TrimSpace(*name) != "" {
			reqMsg["name"] = strings.TrimSpace(*name)
		}
		// The protocol field is runOnCreate; `runNow` was not read, so --run-now did nothing. Sent
		// either way: like the Node CLI, a schedule created here waits for its first slot unless
		// asked to run now, interval cadences included.
		reqMsg["runOnCreate"] = *runNow
		if text := strings.TrimSpace(*expiresIn); text != "" {
			duration, durationErr := duration.ParseDuration(text)
			if durationErr != nil {
				return durationErr
			}
			reqMsg["expiresAt"] = time.Now().UTC().Add(duration).Format(time.RFC3339)
		}
		if *maxRuns > 0 {
			reqMsg["maxRuns"] = *maxRuns
		}

		if err := sendSessionReq(ctx, ws, reqMsg); err != nil {
			return err
		}
		payload, err := waitSessionResp(ctx, ws, "schedule.create.response", "")
		if err != nil {
			return err
		}
		if *asJSON {
			b, _ := json.MarshalIndent(payload["schedule"], "", "  ")
			fmt.Fprintln(stdout, string(b))
			return nil
		}
		sched, _ := payload["schedule"].(map[string]any)
		fmt.Fprintf(stdout, "%v\n", sched["id"])
		return nil

	case "list", "ls":
		fs := flag.NewFlagSet("heartbeat list", flag.ContinueOnError)
		addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ws, err := dialDaemonWS(ctx, *addr)
		if err != nil {
			return err
		}
		defer ws.CloseNow()

		if err := sendSessionReq(ctx, ws, map[string]any{
			"type":      "schedule.list.request",
			"requestId": "req_hb_list",
		}); err != nil {
			return err
		}
		payload, err := waitSessionResp(ctx, ws, "schedule.list.response", "")
		if err != nil {
			return err
		}
		if *asJSON {
			b, _ := json.MarshalIndent(payload["schedules"], "", "  ")
			fmt.Fprintln(stdout, string(b))
			return nil
		}
		schedules, _ := payload["schedules"].([]any)
		for _, raw := range schedules {
			s, _ := raw.(map[string]any)
			fmt.Fprintf(stdout, "%v\t%v\t%v\n", s["id"], s["status"], s["prompt"])
		}
		return nil

	case "delete", "rm":
		fs := flag.NewFlagSet("heartbeat delete", flag.ContinueOnError)
		addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return errors.New("usage: byspace heartbeat delete [options] <schedule-id>")
		}
		schedID := fs.Arg(0)

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ws, err := dialDaemonWS(ctx, *addr)
		if err != nil {
			return err
		}
		defer ws.CloseNow()

		if err := sendSessionReq(ctx, ws, map[string]any{
			"type":       "schedule.delete.request",
			"requestId":  "req_hb_del",
			"scheduleId": schedID,
		}); err != nil {
			return err
		}
		_, err = waitSessionResp(ctx, ws, "schedule.delete.response", "")
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "deleted %s\n", schedID)
		return nil

	case "update":
		// Without this a schedule's prompt or cadence could only be changed by deleting and
		// recreating it, which loses its run history.
		fs := flag.NewFlagSet("schedule update", flag.ContinueOnError)
		addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
		cronExpr := fs.String("cron", "", "cron expression")
		every := fs.String("every", "", "interval: 90s / 15m / 2h / 1d, or a bare number of minutes")
		name := fs.String("name", "", "schedule name")
		maxRuns := fs.Int("max-runs", 0, "maximum number of runs (0 = unlimited)")
		noMaxRuns := fs.Bool("no-max-runs", false, "clear the run limit")
		expiresIn := fs.String("expires-in", "", "stop scheduling after this duration (e.g. 7d)")
		noExpiresIn := fs.Bool("no-expires-in", false, "clear the expiry")
		asJSON := fs.Bool("json", false, "output JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return errors.New("usage: byspace schedule update <schedule-id> [flags]")
		}
		scheduleID := fs.Arg(0)
		payload := map[string]any{}
		if prompt := strings.TrimSpace(strings.Join(fs.Args()[1:], " ")); prompt != "" {
			payload["prompt"] = prompt
		}
		if *cronExpr != "" {
			payload["cadence"] = map[string]any{"type": "cron", "expression": *cronExpr}
		} else if strings.TrimSpace(*every) != "" {
			// The same conversion `heartbeat create` uses, so the two commands disagree about
			// nothing.
			interval, intervalErr := duration.ParseDuration(*every)
			if intervalErr != nil {
				return intervalErr
			}
			if _, cronErr := duration.EveryMsToFiveFieldCron(interval.Milliseconds()); cronErr != nil {
				return fmt.Errorf("%s: %w; use --cron for calendar schedules", *every, cronErr)
			}
			payload["cadence"] = map[string]any{"type": "every", "everyMs": interval.Milliseconds()}
		}
		if *name != "" {
			payload["name"] = *name
		}
		if *noMaxRuns {
			// An explicit null is how the patch says "remove the limit"; omitting the key would
			// leave the old value in place.
			payload["maxRuns"] = nil
		} else if *maxRuns > 0 {
			payload["maxRuns"] = *maxRuns
		}
		switch {
		case *noExpiresIn:
			payload["expiresAt"] = nil
		case strings.TrimSpace(*expiresIn) != "":
			duration, durationErr := duration.ParseDuration(*expiresIn)
			if durationErr != nil {
				return durationErr
			}
			payload["expiresAt"] = time.Now().UTC().Add(duration).Format(time.RFC3339)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ws, err := dialDaemonWS(ctx, *addr)
		if err != nil {
			return err
		}
		defer ws.CloseNow()
		// The CLI is a one-shot patch. Start its edit here and send only the
		// caller's explicit flags. A concurrent change fails without retrying.
		if err := sendSessionReq(ctx, ws, map[string]any{
			"type": "schedule.inspect.request", "requestId": "cli_schedule_base", "scheduleId": scheduleID,
		}); err != nil {
			return err
		}
		base, err := waitSessionResp(ctx, ws, "schedule.inspect.response", "")
		if err != nil {
			return err
		}
		record, _ := base["schedule"].(map[string]any)
		revision, _ := record["revision"].(string)
		if record["id"] != scheduleID || revision == "" {
			return errors.New("missing schedule edit revision")
		}
		payload["type"], payload["requestId"] = "schedule.update.request", "cli_schedule_update"
		payload["scheduleId"], payload["expectedRevision"] = scheduleID, revision
		if err := sendSessionReq(ctx, ws, payload); err != nil {
			return err
		}
		resp, err := waitSessionResp(ctx, ws, "schedule.update.response", "")
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(stdout, resp)
		}
		fmt.Fprintf(stdout, "updated %s\n", scheduleID)
		return nil

	case "inspect", "logs", "pause", "resume", "run-once":
		fs := flag.NewFlagSet("schedule "+sub, flag.ContinueOnError)
		addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: byspace schedule %s <schedule-id>", sub)
		}
		schedID := fs.Arg(0)

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		ws, err := dialDaemonWS(ctx, *addr)
		if err != nil {
			return err
		}
		defer ws.CloseNow()

		reqTypes := map[string]string{
			"inspect":  "schedule.inspect.request",
			"logs":     "schedule.logs.request",
			"pause":    "schedule.pause.request",
			"resume":   "schedule.resume.request",
			"run-once": "schedule.run_once.request",
		}
		reqType, ok := reqTypes[sub]
		if !ok {
			return fmt.Errorf("unknown schedule subcommand %q", sub)
		}
		respType := strings.TrimSuffix(reqType, ".request") + ".response"
		if err := sendSessionReq(ctx, ws, map[string]any{
			"type":       reqType,
			"requestId":  "req_hb_" + sub,
			"scheduleId": schedID,
		}); err != nil {
			return err
		}
		resp, err := waitSessionResp(ctx, ws, respType, "")
		if err != nil {
			return err
		}
		b, _ := json.MarshalIndent(resp, "", "  ")
		fmt.Fprintln(stdout, string(b))
		return nil

	default:
		return fmt.Errorf("unknown heartbeat subcommand %q", sub)
	}
}

func runWorktreeCmd(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: byspace worktree <create|list|archive> [options]")
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "create":
		fs := flag.NewFlagSet("worktree create", flag.ContinueOnError)
		addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
		cwd := fs.String("cwd", "", "repository directory")
		mode := fs.String("mode", "", "branch-off | checkout-branch | checkout-pr")
		newBranch := fs.String("new-branch", "", "branch to create (branch-off)")
		baseRef := fs.String("base", "", "base git ref (branch-off)")
		branch := fs.String("branch", "", "existing branch to check out (checkout-branch)")
		prNumber := fs.String("pr", "", "pull request number to check out (checkout-pr)")
		fs.StringVar(prNumber, "pr-number", "", "alias for --pr")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		slug := ""
		if fs.NArg() > 0 {
			slug = fs.Arg(0)
		}
		workCwd := strings.TrimSpace(*cwd)
		if workCwd == "" {
			workCwd, _ = os.Getwd()
		}
		request, buildErr := buildWorktreeCreateRequest(worktreeCreateOptions{
			Mode:      *mode,
			Slug:      slug,
			NewBranch: *newBranch,
			Base:      *baseRef,
			Branch:    *branch,
			PRNumber:  *prNumber,
		}, workCwd)
		if buildErr != nil {
			return buildErr
		}

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		ws, err := dialDaemonWS(ctx, *addr)
		if err != nil {
			return err
		}
		defer ws.CloseNow()

		request["type"] = "workspace.worktree.create.request"
		request["requestId"] = "req_wt_create"
		if err := sendSessionReq(ctx, ws, request); err != nil {
			return err
		}
		payload, err := waitSessionResp(ctx, ws, "workspace.worktree.create.response", "")
		if err != nil {
			return err
		}
		if errStr, _ := payload["error"].(string); errStr != "" {
			return errors.New(errStr)
		}
		wsObj, _ := payload["workspace"].(map[string]any)
		fmt.Fprintf(stdout, "%v\t%v\n", wsObj["id"], wsObj["workspaceDirectory"])
		return nil

	case "list", "ls":
		fs := flag.NewFlagSet("worktree list", flag.ContinueOnError)
		addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
		cwd := fs.String("cwd", "", "repository directory")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		workCwd := strings.TrimSpace(*cwd)
		if workCwd == "" {
			workCwd, _ = os.Getwd()
		}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ws, err := dialDaemonWS(ctx, *addr)
		if err != nil {
			return err
		}
		defer ws.CloseNow()

		if err := sendSessionReq(ctx, ws, map[string]any{
			"type":      "workspace.worktree.list.request",
			"requestId": "req_wt_list",
			"cwd":       workCwd,
		}); err != nil {
			return err
		}
		payload, err := waitSessionResp(ctx, ws, "workspace.worktree.list.response", "")
		if err != nil {
			return err
		}
		wts, _ := payload["worktrees"].([]any)
		for _, raw := range wts {
			w, _ := raw.(map[string]any)
			fmt.Fprintf(stdout, "%v\t%v\n", w["branch"], w["worktreePath"])
		}
		return nil

	case "archive":
		return runWorktreeArchive(rest, stdout)

	default:
		return fmt.Errorf("unknown worktree subcommand %q", sub)
	}
}

// runWorktreeArchive archives a worktree by directory name or branch.
//
// The daemon's archive RPC takes a path, but a person knows the worktree by its branch or its
// directory name — so the name is resolved against the worktree list first, exactly the way the
// node CLI did. Archiving by a guessed path would either do nothing (a stale path, a silent ok) or
// hit the wrong worktree.
func runWorktreeArchive(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("worktree archive", flag.ContinueOnError)
	force := fs.Bool("force", false, "confirm removal of uncommitted changes")
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	cwd := fs.String("cwd", "", "repository directory")
	if err := parseInterspersedChiefFlags(fs, args); err != nil {
		return err
	}
	name := ""
	if fs.NArg() > 0 {
		name = strings.TrimSpace(fs.Arg(0))
	}
	if name == "" {
		return errors.New("usage: byspace worktree archive <name|branch> [--cwd <repo>] [--force]")
	}
	workCwd := strings.TrimSpace(*cwd)
	if workCwd == "" {
		workCwd, _ = os.Getwd()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "workspace.worktree.list.request",
		"requestId": "req_wt_archive_list",
		"cwd":       workCwd,
	}); err != nil {
		return err
	}
	list, err := waitSessionResp(ctx, ws, "workspace.worktree.list.response", "")
	if err != nil {
		return err
	}
	entries, _ := list["worktrees"].([]any)
	matchPath := ""
	matchBranch := ""
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		path, _ := entry["worktreePath"].(string)
		branch, _ := entry["branch"].(string)
		// The name a person types is either the path, the last path component or the branch;
		// The stale-workspace lookup below uses the same normalized matcher.
		if worktreeNameMatches(name, []string{path, filepath.Base(path), branch}) {
			matchPath = path
			matchBranch = branch
			break
		}
	}
	if matchPath != "" {
		if err := sendSessionReq(ctx, ws, map[string]any{
			"type":         "workspace.worktree.archive.request",
			"requestId":    "req_wt_archive",
			"force":        *force,
			"worktreePath": matchPath,
			"scope":        "worktree",
			"repoRoot":     workCwd,
			"branchName":   matchBranch,
		}); err != nil {
			return err
		}
		payload, err := waitSessionResp(ctx, ws, "workspace.worktree.archive.response", "")
		if err != nil {
			return err
		}
		if failure, ok := payload["error"].(map[string]any); ok {
			return fmt.Errorf("worktree archive: %v", failure["message"])
		}
		printWorkspaceArchiveResult(stdout, filepath.Base(matchPath), payload)
		return nil
	}

	// The git worktree may already be gone (removed externally or partially cleaned up).
	// Resolve the same branch/slug against BySpace workspace records so the stale record
	// can still be archived instead of failing with "no worktree named".
	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "workspace.list.request",
		"requestId": "req_wt_archive_ws",
	}); err != nil {
		return err
	}
	workspaceList, err := waitSessionResp(ctx, ws, "workspace.list.response", "")
	if err != nil {
		return err
	}
	matches := staleWorkspaceArchiveMatches(workspaceList, name, workCwd)
	if len(matches) == 0 {
		return fmt.Errorf("no worktree named %q in %s", name, workCwd)
	}
	if len(matches) > 1 {
		return fmt.Errorf("worktree name %q matches %d stale workspaces in %s; use a unique worktree slug", name, len(matches), workCwd)
	}
	connResp, err := sendWorkspaceArchive(ctx, ws, matches[0].id, "req_wt_archive_ws", *force)
	if err != nil {
		return err
	}
	printWorkspaceArchiveResult(stdout, matches[0].label, connResp)
	return nil
}

type staleWorkspaceMatch struct {
	id    string
	label string
}

func staleWorkspaceArchiveMatches(list map[string]any, name, workCwd string) []staleWorkspaceMatch {
	entries, _ := list["entries"].([]any)
	var matches []staleWorkspaceMatch
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		if entry == nil {
			continue
		}
		if !isStaleOwnedWorktreeEntry(entry) {
			continue
		}
		root, _ := entry["projectRootPath"].(string)
		if !pathutil.AreEquivalent(root, workCwd) {
			continue
		}
		id, _ := entry["id"].(string)
		slug, _ := entry["worktreeSlug"].(string)
		dir, _ := entry["workspaceDirectory"].(string)
		base := ""
		if dir != "" {
			base = filepath.Base(filepath.Clean(dir))
		}
		branch := ""
		if project, ok := entry["project"].(map[string]any); ok {
			if checkout, ok := project["checkout"].(map[string]any); ok {
				branch, _ = checkout["currentBranch"].(string)
			}
		}
		if id == "" || !worktreeNameMatches(name, []string{slug, base, branch}) {
			continue
		}
		label := base
		if display, _ := entry["name"].(string); display != "" {
			label = display
		}
		matches = append(matches, staleWorkspaceMatch{id: id, label: label})
	}
	return matches
}

func isStaleOwnedWorktreeEntry(entry map[string]any) bool {
	if kind, _ := entry["workspaceKind"].(string); kind != "worktree" {
		return false
	}
	if entry["gitRuntime"] != nil {
		return false
	}
	project, _ := entry["project"].(map[string]any)
	checkout, _ := project["checkout"].(map[string]any)
	owned, _ := checkout["isBySpaceOwnedWorktree"].(bool)
	return owned
}

func worktreeNameMatches(want string, candidates []string) bool {
	norm := func(s string) string {
		return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), "\\", "/"))
	}
	wantNorm := norm(want)
	if wantNorm == "" {
		return false
	}
	wantSlug := strings.ReplaceAll(wantNorm, "/", "-")
	for _, candidate := range candidates {
		candidateNorm := norm(candidate)
		if candidateNorm == "" {
			continue
		}
		candidateSlug := strings.ReplaceAll(candidateNorm, "/", "-")
		if candidateNorm == wantNorm || candidateNorm == wantSlug || candidateSlug == wantNorm || candidateSlug == wantSlug {
			return true
		}
	}
	return false
}

func sendWorkspaceArchive(ctx context.Context, ws cliWS, workspaceID, requestID string, force bool) (map[string]any, error) {
	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":        "workspace.archive.request",
		"force":       force,
		"requestId":   requestID,
		"workspaceId": workspaceID,
	}); err != nil {
		return nil, err
	}
	payload, err := waitSessionResp(ctx, ws, "workspace.archive.response", "")
	if err != nil {
		return nil, err
	}
	if errStr, _ := payload["error"].(string); errStr != "" {
		return payload, errors.New(errStr)
	}
	return payload, nil
}

func printWorkspaceArchiveResult(stdout io.Writer, label string, payload map[string]any) {
	fmt.Fprintf(stdout, "%s\tarchived\n", label)
	if left, ok := payload["directoryLeftBehind"].(map[string]any); ok {
		fmt.Fprintf(stdout, "directory not removed: %s: %s\n", left["path"], left["reason"])
	}
}

type daemonPairingOfferPayload struct {
	EndpointID *string `json:"endpointId"`
	Label      *string `json:"label"`
	Address    *string `json:"address"`
	UseTLS     *bool   `json:"useTls"`
	URL        *string `json:"url"`
}

func decodeDaemonPairingOffers(payload map[string]any) ([]server.PairingOfferEndpoint, error) {
	raw, present := payload["offers"]
	if !present || raw == nil {
		return nil, errors.New("daemon pairing offer response is missing offers")
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("encode pairing offers: %w", err)
	}
	var entries []daemonPairingOfferPayload
	if err := json.Unmarshal(encoded, &entries); err != nil {
		return nil, fmt.Errorf("invalid pairing offers: %w", err)
	}
	offers := make([]server.PairingOfferEndpoint, 0, len(entries))
	for index, entry := range entries {
		if entry.EndpointID == nil || strings.TrimSpace(*entry.EndpointID) == "" ||
			entry.Label == nil ||
			entry.Address == nil || strings.TrimSpace(*entry.Address) == "" ||
			entry.UseTLS == nil ||
			entry.URL == nil || strings.TrimSpace(*entry.URL) == "" {
			return nil, fmt.Errorf("pairing offer %d is missing required fields", index)
		}
		offers = append(offers, server.PairingOfferEndpoint{
			EndpointID: strings.TrimSpace(*entry.EndpointID),
			Label:      strings.TrimSpace(*entry.Label),
			Address:    strings.TrimSpace(*entry.Address),
			UseTLS:     *entry.UseTLS,
			URL:        strings.TrimSpace(*entry.URL),
		})
	}
	return offers, nil
}

func runPairCmd(version string, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("pair", flag.ContinueOnError)
	homeDir := fs.String("home", "", "byspace home directory")
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+"); empty mints offers offline")
	relayFilter := ""
	fs.StringVar(&relayFilter, "relay", "", "filter enabled relay endpoints by label or address")
	fs.StringVar(&relayFilter, "relay-filter", "", "filter enabled relay endpoints by label or address")
	appURL := fs.String("app-url", os.Getenv("BYSPACE_APP_BASE_URL"), "web app base URL override for offline offers")
	noQR := fs.Bool("no-qr", false, "skip QR codes and print only the links")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var (
		offers []server.PairingOfferEndpoint
		err    error
	)
	if strings.TrimSpace(*appURL) != "" {
		offers, err = buildOfflinePairingOffers(version, *homeDir, *appURL)
	} else {
		offers, err = pairingOffers(version, *homeDir, *addr)
	}
	if err != nil {
		return err
	}
	filter := strings.ToLower(strings.TrimSpace(relayFilter))
	if filter != "" {
		filtered := make([]server.PairingOfferEndpoint, 0, len(offers))
		for _, offer := range offers {
			if strings.Contains(strings.ToLower(offer.Label), filter) ||
				strings.Contains(strings.ToLower(offer.Address), filter) {
				filtered = append(filtered, offer)
			}
		}
		offers = filtered
		if len(offers) == 0 {
			return fmt.Errorf("no enabled relay endpoint matches %q", relayFilter)
		}
	}
	if len(offers) == 0 {
		if strings.TrimSpace(*addr) != "" {
			return fmt.Errorf("the daemon at %s has no enabled relay endpoints, so it has no pairing offer; enable a relay endpoint and retry", *addr)
		}
		return errors.New("no enabled relay endpoints; enable one with `byspace onboard --relay` or `byspace onboard --relay-endpoint <host:port>`")
	}
	for _, offer := range offers {
		if len(offers) > 1 && strings.TrimSpace(offer.Label) != "" {
			fmt.Fprintln(stdout, offer.Label)
		}
		if !*noQR {
			switch qr, reason := renderPairingQRCode(offer.URL, stdout); {
			case qr != "":
				fmt.Fprintln(stdout, qr)
			case reason != "":
				fmt.Fprintln(stdout, reason)
			}
		}
		fmt.Fprintln(stdout, offer.URL)
	}
	return nil
}

// renderPairingQRCode renders the offer as a terminal QR code.
//
// Returns either the rendering or a one-line explanation of why it was skipped, so the caller can
// print the reason where the code would have been.
func renderPairingQRCode(url string, stdout io.Writer) (string, string) {
	qr, err := server.RenderASCIIQRCode(url)
	if err != nil {
		return "", "QR code unavailable; use the pairing link below."
	}
	if !term.IsTerminal(int(os.Stdout.Fd())) {
		// Piped output, a CI log, a script. Printing the code there would fill the log with block
		// characters nobody can scan.
		return "", ""
	}
	// Only skip when the width is known to be too small. A terminal can report zero columns — a
	// pty without a winsize does — and treating that as "too narrow" hid the code on terminals
	// that could have shown it.
	columns, _, sizeErr := term.GetSize(int(os.Stdout.Fd()))
	if sizeErr == nil && columns > 0 {
		if width := widestLine(qr); columns <= width {
			return "", fmt.Sprintf("QR code not shown: the terminal is %d columns, it needs %d. Resize and rerun, or use the link below.", columns, width+1)
		}
	}
	_ = stdout
	return qr, ""
}

// widestLine is the visible width of a block of text, in terminal columns.
func widestLine(text string) int {
	widest := 0
	for _, line := range strings.Split(text, "\n") {
		if len([]rune(line)) > widest {
			widest = len([]rune(line))
		}
	}
	return widest
}

// pairingOffers asks the running daemon for its per-endpoint pairing offers.
//
// The daemon is the only party that knows which Relay endpoints are actually configured and what
// their public address/TLS pair is. When no daemon is reachable the offers are minted from the
// home's persisted config, but never boot the home: server.New writes daemon state.
func pairingOffers(version, homeDir, addr string) ([]server.PairingOfferEndpoint, error) {
	explicitAddr := strings.TrimSpace(addr) != ""
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, addr)
	if err != nil {
		if explicitAddr {
			return nil, fmt.Errorf("no daemon reachable at %s (%v); refusing to mint offers for a different home — start that daemon, or run `byspace pair` with no --addr to mint for this home", addr, err)
		}
		return buildOfflinePairingOffers(version, homeDir, "")
	}
	defer ws.CloseNow()

	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "daemon.get_pairing_offer.request",
		"requestId": "req_pair",
	}); err != nil {
		return nil, err
	}
	payload, err := waitSessionResp(ctx, ws, "daemon.get_pairing_offer.response", "")
	if err != nil {
		return nil, err
	}
	return decodeDaemonPairingOffers(payload)
}

// buildOfflinePairingOffers mints one offer per enabled persisted Relay endpoint without asking a
// daemon. It reads the home's own config and identity files and never constructs a Server.
func buildOfflinePairingOffers(version, homeDir, appURL string) ([]server.PairingOfferEndpoint, error) {
	resolvedHome := homeDir
	if resolved, err := home.Resolve(homeDir); err == nil {
		resolvedHome = resolved
	}
	serverID, err := home.GetOrCreateServerID(resolvedHome)
	if err != nil {
		return nil, err
	}
	_, pubKeyB64, err := home.LoadOrCreateKeyPair(resolvedHome)
	if err != nil {
		return nil, err
	}
	cfg := store.New(resolvedHome).LoadDaemonConfig()
	if strings.TrimSpace(appURL) == "" {
		appURL = server.StoredAppBaseURL(cfg)
	}
	endpoints, err := server.ResolveRelayEndpoints(cfg)
	if err != nil {
		return nil, err
	}
	return server.BuildPairingOffers(server.PairingOfferBuildInput{
		Identity: server.PairingOfferIdentity{
			ServerID:     serverID,
			PublicKeyB64: pubKeyB64,
			Version:      version,
		},
		AppBaseURL: appURL,
		Endpoints:  endpoints,
	})
}

// resolveProviderAndModel splits only the outer provider, preserving native model IDs with slashes.
func resolveProviderAndModel(providerFlag, modelFlag string) (string, string, error) {
	provider := strings.TrimSpace(providerFlag)
	model := strings.TrimSpace(modelFlag)
	if provider == "" {
		return "", "", errors.New("Provider is required. Pass --provider <provider> or --provider <provider>/<model>; `byspace provider ls` lists providers")
	}
	slash := strings.Index(provider, "/")
	if slash == -1 {
		return provider, model, nil
	}
	name := strings.TrimSpace(provider[:slash])
	fromProvider := strings.TrimSpace(provider[slash+1:])
	if name == "" || fromProvider == "" {
		return "", "", errors.New("--provider must be <provider> or <provider>/<model>")
	}
	if model != "" && model != fromProvider {
		return "", "", errors.New("--provider names a model and --model names another")
	}
	return name, fromProvider, nil
}
