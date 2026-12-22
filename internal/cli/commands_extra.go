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

	"github.com/coder/websocket"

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
			workCwd := strings.TrimSpace(*cwd)
			if workCwd == "" {
				workCwd, _ = os.Getwd()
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
			"type":      "schedule/create",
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
		payload, err := waitSessionResp(ctx, ws, "schedule/create/response", "")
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
			"type":      "schedule/list",
			"requestId": "req_hb_list",
		}); err != nil {
			return err
		}
		payload, err := waitSessionResp(ctx, ws, "schedule/list/response", "")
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
			"type":       "schedule/delete",
			"requestId":  "req_hb_del",
			"scheduleId": schedID,
		}); err != nil {
			return err
		}
		_, err = waitSessionResp(ctx, ws, "schedule/delete/response", "")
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
		if err := sendSessionReq(ctx, ws, map[string]any{
			"type": "schedule/update", "requestId": "cli_schedule_update",
			"scheduleId": scheduleID, "patch": payload,
		}); err != nil {
			return err
		}
		resp, err := waitSessionResp(ctx, ws, "schedule/update/response", "")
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

		reqType := "schedule/" + sub
		respType := reqType + "/response"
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

		request["type"] = "create_byspace_worktree_request"
		request["requestId"] = "req_wt_create"
		if err := sendSessionReq(ctx, ws, request); err != nil {
			return err
		}
		payload, err := waitSessionResp(ctx, ws, "create_byspace_worktree_response", "")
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
			"type":      "byspace_worktree_list_request",
			"requestId": "req_wt_list",
			"cwd":       workCwd,
		}); err != nil {
			return err
		}
		payload, err := waitSessionResp(ctx, ws, "byspace_worktree_list_response", "")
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
		"type":      "byspace_worktree_list_request",
		"requestId": "req_wt_archive_list",
		"cwd":       workCwd,
	}); err != nil {
		return err
	}
	list, err := waitSessionResp(ctx, ws, "byspace_worktree_list_response", "")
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
			"type":         "byspace_worktree_archive_request",
			"requestId":    "req_wt_archive",
			"force":        *force,
			"worktreePath": matchPath,
			"scope":        "worktree",
			"repoRoot":     workCwd,
			"branchName":   matchBranch,
		}); err != nil {
			return err
		}
		payload, err := waitSessionResp(ctx, ws, "byspace_worktree_archive_response", "")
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
		"type":      "fetch_workspaces_request",
		"requestId": "req_wt_archive_ws",
	}); err != nil {
		return err
	}
	workspaceList, err := waitSessionResp(ctx, ws, "fetch_workspaces_response", "")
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

func sendWorkspaceArchive(ctx context.Context, ws *websocket.Conn, workspaceID, requestID string, force bool) (map[string]any, error) {
	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":        "archive_workspace_request",
		"force":       force,
		"requestId":   requestID,
		"workspaceId": workspaceID,
	}); err != nil {
		return nil, err
	}
	payload, err := waitSessionResp(ctx, ws, "archive_workspace_response", "")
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

func runPairCmd(version string, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("pair", flag.ContinueOnError)
	homeDir := fs.String("home", "", "byspace home directory")
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+"); empty mints the offer offline")
	relayEndpoint := fs.String("relay", os.Getenv("BYSPACE_RELAY_ENDPOINT"), "relay host:port")
	useTLS := fs.Bool("tls", true, "use TLS for relay")
	appURL := fs.String("app-url", os.Getenv("BYSPACE_APP_BASE_URL"), "web app base URL")
	noQR := fs.Bool("no-qr", false, "skip the QR code and print only the link")
	if err := fs.Parse(args); err != nil {
		return err
	}

	url, err := pairingOfferURL(version, *homeDir, *addr)
	if err != nil {
		return err
	}
	if *relayEndpoint != "" || *appURL != "" || !*useTLS {
		// An explicit flag means the operator wants those values, not whatever the daemon has.
		url = buildOfflinePairingOffer(version, *homeDir, *relayEndpoint, *useTLS, *appURL)
	}
	// The QR code is the default, not an opt-in.
	//
	// The reference CLI always printed one — `formatPairingInstructions` renders "Scan to pair"
	// unconditionally — because pairing with a phone means scanning. Requiring a flag meant the
	// common case, running `byspace pair` and picking up the phone, printed nothing to scan.
	//
	// Its absence is explained rather than silent: a narrow terminal cannot fit the symbol, and a
	// link without that explanation looks like the feature is missing.
	if !*noQR {
		switch qr, reason := renderPairingQRCode(url, stdout); {
		case qr != "":
			fmt.Fprintln(stdout, qr)
		case reason != "":
			fmt.Fprintln(stdout, reason)
		}
	}
	fmt.Fprintln(stdout, url)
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

// pairingOfferURL asks the running daemon for its pairing offer.
//
// The daemon is the only party that knows how the relay is actually configured: which public
// endpoint clients should dial, whether it is behind TLS, and which app origin this build belongs
// to. Minting the offer in-process uses the defaults instead, so an operator who pointed the relay
// at their own host got a link to the hosted relay.
func pairingOfferURL(version, homeDir, addr string) (string, error) {
	explicitAddr := strings.TrimSpace(addr) != ""
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, addr)
	if err != nil {
		// No daemon running: fall back to the offline offer rather than failing. `pair` is also
		// how people mint a link before starting the daemon.
		//
		// But only when the operator did not name a daemon. An offline offer carries the identity
		// of `homeDir` — the default home when --home is unset — which is a different serverId and
		// key than the --addr daemon that could not be reached. Silently minting it would hand back
		// a link that pairs a device against the wrong daemon, with nothing to say so. Name the
		// failure instead.
		if explicitAddr {
			return "", fmt.Errorf("no daemon reachable at %s (%v); refusing to mint an offer for a different home — start that daemon, or run `byspace pair` with no --addr to mint for this home", addr, err)
		}
		return buildOfflinePairingOffer(version, homeDir, "", true, ""), nil
	}
	defer ws.CloseNow()

	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "daemon.get_pairing_offer.request",
		"requestId": "req_pair",
	}); err != nil {
		return "", err
	}
	payload, err := waitSessionResp(ctx, ws, "daemon.get_pairing_offer.response", "")
	if err != nil {
		return "", err
	}
	url, _ := payload["url"].(string)
	if strings.TrimSpace(url) == "" {
		// The daemon only answers with a url when its relay is on, and a daemon that has never
		// been configured reads as off — node defaults the relay to enabled, so this is the
		// common case on a fresh home. `pair` is a manual command: someone who runs it wants a
		// link, so mint one from the defaults rather than making them configure the relay first.
		//
		// The named-daemon case is the same hazard as the unreachable one: this daemon has no
		// offer, and an offline mint would describe a different home. Report the real reason.
		if explicitAddr {
			return "", fmt.Errorf("the daemon at %s has no relay configured, so it has no pairing offer; enable its relay and retry", addr)
		}
		return buildOfflinePairingOffer(version, homeDir, "", true, ""), nil
	}
	return url, nil
}

// buildOfflinePairingOffer mints an offer without asking a daemon.
//
// It reads the home's own config first. Minting purely from the version sent an operator whose home
// names `app.baseUrl: https://app.byspace.cc.cd` a link to the prerelease app, because the fallback
// derived the origin from "this build's version has a hyphen" — the offer pointed at a different
// deployment than the daemon's owner had configured and was using.
func buildOfflinePairingOffer(version, homeDir, relayEndpoint string, useTLS bool, appURL string) string {
	// Resolve first. `--home` unset means the default home, and an empty string would read no config
	// at all — the offer then fell back to the version-derived origin even though the home it was
	// minted for names one.
	resolvedHome := homeDir
	if resolved, err := home.Resolve(homeDir); err == nil {
		resolvedHome = resolved
	}
	// Read the home's identity rather than constructing a Server. server.New runs the daemon's
	// boot path — EnsureHomeWorkspace, writing the CLI credential, rebuilding the workspace
	// registry, restoring terminal sessions — and it runs all of that just to print a link.
	// `byspace pair --addr <an unreachable daemon>` falls through to here, so that boot path was
	// aimed at whatever home the command resolved to: a command asked for a link wrote the home it
	// was pointed at.
	serverID, err := home.GetOrCreateServerID(resolvedHome)
	if err != nil {
		return ""
	}
	_, pubKeyB64, err := home.LoadOrCreateKeyPair(resolvedHome)
	if err != nil {
		return ""
	}
	cfg := store.New(resolvedHome).LoadDaemonConfig()
	if strings.TrimSpace(appURL) == "" {
		appURL = server.StoredAppBaseURL(cfg)
	}
	if strings.TrimSpace(relayEndpoint) == "" {
		if relay := server.ResolveRelayConfig(cfg); relay.Enabled {
			relayEndpoint = relay.ClientRelayEndpoint()
			useTLS = relay.ClientRelayUseTLS()
		}
	}
	return server.BuildPairingOfferURLForHome(serverID, pubKeyB64, version, relayEndpoint, useTLS, appURL)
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
