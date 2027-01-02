package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/ByteTrue/byspace/internal/local"
)

var workspaceUsage = map[string]string{
	"archive": "archive <workspace-id> [--force]  Archive a workspace despite warnings with --force",
	"setup":   "setup <workspace-id>  Run an approved worktree setup",
	"create": `create [--title <title>] [--background | --no-background]
  --isolation <managed|local|worktree>  Default: managed
  --path <path>                        Directory or source checkout
  --project <id>                       Existing project
  --worktree-slug <slug>               Managed worktree folder
  --mode branch-off [--new-branch <name>] [--base <ref>]
  --mode checkout-branch --branch <name>
  --mode checkout-pr --pr-number <n> [--forge <forge>]`,
	"rename": "rename <workspace-id> <title> | --reset",
}

func (o options) workspaceMutation() bool {
	return o.cmd == "workspace" && len(o.args) > 0 && workspaceUsage[o.args[0]] != ""
}
func (o options) directoryMutation() bool { return o.projectMutation() || o.workspaceMutation() }

func workspaceValueFlag(key string) bool {
	switch key {
	case "--isolation", "--path", "--project", "--title", "--mode", "--worktree-slug", "--new-branch", "--base", "--branch", "--pr-number", "--forge":
		return true
	}
	return false
}

func workspaceSource(flags map[string]string) (result, error) {
	has := func(keys ...string) bool {
		for _, k := range keys {
			if _, ok := flags[k]; ok {
				return true
			}
		}
		return false
	}
	isolation := flags["--isolation"]
	tree := has("--mode", "--worktree-slug", "--new-branch", "--base", "--branch", "--pr-number", "--forge")
	if !has("--isolation") {
		if has("--path", "--project") || tree {
			return nil, errors.New("--isolation <local|worktree|managed> is required when specifying path, project, or worktree options")
		}
		isolation = "managed"
	}
	if isolation != "worktree" && tree {
		return nil, errors.New("Worktree options require --isolation worktree")
	}
	if isolation == "managed" {
		if has("--path", "--project") {
			return nil, errors.New("--path and --project cannot be set with --isolation managed")
		}
		return result{"kind": "managed_directory"}, nil
	}
	if isolation != "local" && isolation != "worktree" {
		return nil, fmt.Errorf("Unsupported workspace isolation: %s", isolation)
	}
	source := result{}
	if project := flags["--project"]; project != "" {
		source["projectId"] = project
	}
	if isolation == "local" || has("--path") || source["projectId"] == nil {
		path, err := local.SelectedDirectory(flags["--path"])
		if err != nil {
			return nil, err
		}
		if isolation == "local" {
			source["kind"], source["path"] = "directory", path
			return source, nil
		}
		source["cwd"] = path
	}
	source["kind"] = "worktree"
	if slug := flags["--worktree-slug"]; slug != "" {
		source["worktreeSlug"] = slug
	}
	mode, ok := flags["--mode"]
	if !ok {
		mode = "branch-off"
	}
	switch mode {
	case "branch-off":
		if has("--branch", "--pr-number", "--forge") {
			return nil, errors.New("--branch, --pr-number, and --forge require a checkout mode")
		}
		source["action"] = mode
		if v := flags["--new-branch"]; v != "" {
			source["branchName"] = v
		}
		if v := flags["--base"]; v != "" {
			source["baseBranch"] = v
		}
	case "checkout-branch":
		if flags["--branch"] == "" {
			return nil, errors.New("--branch is required for --mode checkout-branch")
		}
		if has("--new-branch", "--base", "--pr-number", "--forge") {
			return nil, errors.New("--new-branch, --base, --pr-number, and --forge are not valid for --mode checkout-branch")
		}
		source["action"], source["refName"] = "checkout", flags["--branch"]
	case "checkout-pr":
		if flags["--pr-number"] == "" {
			return nil, errors.New("--pr-number is required for --mode checkout-pr")
		}
		n, err := strconv.Atoi(flags["--pr-number"])
		if err != nil || n <= 0 {
			return nil, errors.New("--pr-number must be a positive integer")
		}
		if has("--new-branch", "--base", "--branch") {
			return nil, errors.New("--new-branch, --base, and --branch are not valid for --mode checkout-pr")
		}
		change := result{"kind": "change_request", "number": n}
		if forge := flags["--forge"]; forge != "" {
			change["forge"] = forge
		}
		source["action"], source["checkoutSource"] = "checkout", change
	default:
		return nil, fmt.Errorf("Unsupported worktree mode: %s", mode)
	}
	return source, nil
}

func workspaceCommand(ctx context.Context, o options) (result, error) {
	action := o.args[0]
	req := result{"requestId": "cli-workspace"}
	if o.literal {
		return nil, errors.New("INVALID_OPTIONS: --string is not a workspace option")
	}
	if action == "archive" {
		if len(o.args) != 2 {
			return nil, errors.New("INVALID_OPTIONS: " + workspaceUsage[action])
		}
		req["type"], req["workspaceId"], req["force"] = "archive_workspace_request", o.args[1], o.force
	} else if action == "setup" {
		if len(o.args) != 2 {
			return nil, errors.New("INVALID_OPTIONS: " + workspaceUsage[action])
		}
		req["type"], req["workspaceId"] = "workspace.setup.run.request", o.args[1]
	} else if action == "rename" {
		if len(o.args) < 2 || len(o.args) > 3 || o.reset && len(o.args) != 2 {
			return nil, errors.New("INVALID_OPTIONS: " + workspaceUsage[action])
		}
		req["type"], req["workspaceId"], req["title"] = "workspace.title.set.request", o.args[1], nil
		if !o.reset {
			if len(o.args) != 3 || strings.TrimSpace(o.args[2]) == "" {
				return nil, errors.New("MISSING_TITLE: Title cannot be empty")
			}
			req["title"] = strings.TrimSpace(o.args[2])
		}
	} else {
		if len(o.args) != 1 {
			return nil, errors.New("INVALID_OPTIONS: unexpected arguments for workspace create")
		}
		source, err := workspaceSource(o.workspace)
		if err != nil {
			return nil, fmt.Errorf("WORKSPACE_CREATE_FAILED: %w", err)
		}
		req["type"], req["source"] = "workspace.create.request", source
		if title := o.workspace["--title"]; title != "" {
			req["title"] = title
		}
		_, hidden := o.workspace["--background"]
		_, visible := o.workspace["--no-background"]
		if hidden && visible {
			return nil, errors.New("INVALID_OPTIONS: conflicting background flags")
		}
		if hidden || visible {
			req["background"] = hidden
		}
		if caller := strings.TrimSpace(os.Getenv("BYSPACE_AGENT_ID")); caller != "" {
			req["callerAgentId"] = caller
		}
	}
	reply, err := sessionCommand(ctx, o, req)
	if action == "archive" {
		if warnings, _ := reply["warnings"].([]any); len(warnings) > 0 {
			var msg strings.Builder
			msg.WriteString("Archive blocked:")
			for _, value := range warnings {
				warning, _ := value.(result)
				msg.WriteString("\n  - ")
				if plugin, ok := warning["plugin"].(result); ok {
					fmt.Fprintf(&msg, "%v: ", plugin["name"])
				}
				fmt.Fprint(&msg, warning["message"])
			}
			msg.WriteString("\nNothing was changed. Re-run with --force to archive anyway.")
			return nil, &commandFailure{"WORKSPACE_ARCHIVE_BLOCKED", msg.String(), result{"workspaceId": o.args[1], "warnings": warnings}}
		}
		if err == nil {
			if stamp, _ := reply["archivedAt"].(string); stamp == "" {
				return nil, errors.New("WORKSPACE_ARCHIVE_FAILED: Workspace archive did not return an archive timestamp")
			}
			reply["status"] = "archived"
			return reply, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("WORKSPACE_%s_FAILED: %w", strings.ToUpper(action), err)
	}
	if action == "setup" {
		started, ok := reply["started"].(bool)
		if !ok {
			return nil, errors.New("WORKSPACE_SETUP_FAILED: missing setup result")
		}
		status := "already_allowed"
		if started {
			status = "started"
		}
		return result{"workspaceId": o.args[1], "status": status}, nil
	}
	if action == "rename" {
		if reply["accepted"] != true {
			return nil, errors.New("WORKSPACE_RENAME_FAILED: rename was not accepted")
		}
		return reply, nil
	}
	w, ok := reply["workspace"].(result)
	if !ok || w["id"] == nil {
		return nil, errors.New("WORKSPACE_CREATE_FAILED: missing workspace descriptor")
	}
	return w, nil
}
