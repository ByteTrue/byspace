package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
)

const usage = `BySpace

  byspace onboard [--listen host:port] [--voice ask|enable|disable] [--no-relay] [--no-mcp]
  byspace daemon start [--timeout seconds]   Start from persistent configuration
  byspace daemon run                         Run in foreground with deployment overrides
  byspace daemon status                      Show live and configured settings
  byspace daemon health                      Fail unless the local worker responds
  byspace daemon config get [path]
  byspace daemon config set <path> <value> [--string]
  byspace daemon config unset <path>
  byspace daemon set-password [--stdin | --remove]
  byspace script ls | start <name> | stop <name> [--workspace id | --cwd dir]
  byspace script review <name> | approve <name> <revision> | revoke <name> [--cwd dir]
  byspace script status @setup|@teardown --workspace id
    Use @port for an executable in the project that allocates service ports.
    Use @setup, @terminals and @teardown for worktree lifecycle commands at their source checkout.
  byspace terminal create [--workspace id | --cwd dir] [--profile id] [--name name]
  byspace terminal ls [--workspace id | --cwd dir | --all]
  byspace terminal capture <id> [--start n] [--end n] [--ansi]
  byspace terminal send-keys <id> [--literal] <keys...>
  byspace terminal kill <id>
  byspace worktree ls [--cwd dir]           List managed worktrees for a Git checkout
  byspace provider ls                      Show provider availability
  byspace provider models <id>             List models reported by this host
  byspace provider login <id>               Sign in interactively with the installed CLI
  byspace provider review <id>              Inspect a custom command on this host without running it
  byspace provider approve <id> <revision>  Approve the reviewed executable and arguments
  byspace provider revoke <id>              Remove local approval
    Restart this daemon to apply approval changes. Commands with environment overrides
    require manual review in the host configuration.
  byspace usage [ls] [--agent <id>] [--refresh]
  byspace usage inspect <report-id> [--refresh]
    Usage is opt-in. Set daemon.usage.sources to a JSON array of source or instance IDs
    and reload. Usage follows each selected CLI profile (IDs codex, omp, muse,
    antigravity). For HTTP sources, set BYSPACE_USAGE_<SOURCE>_TOKEN in the
    daemon environment (uppercase ID, hyphens become underscores) and restart.
    OpenRouter credits use BYSPACE_USAGE_OPENROUTER_HOST_MANAGEMENT_TOKEN.
    Remove an ID and reload to revoke.
  byspace schedule create <prompt> --provider <provider/model> --cron <expr> [--timezone <iana>] [--cwd <dir>] [--run-now] [--no-archive-on-finish]
  byspace heartbeat create <prompt> --cron <expr> [--timezone <iana>]  (current agent only)
  byspace schedule | heartbeat  ls | inspect | logs | pause | resume | update | run-once | delete
  byspace host allow <origin> <linkPublicKey> <workspaceId> <accountId> | revoke <origin>
  byspace host identity | ls | receipts <id> | enable <id> | disable <id> | rm <id>
  byspace host add <direct|relay> <address> <serverId> <publicKey>
  byspace host update|replace <id> <direct|relay> <address> <serverId> <publicKey>
  byspace agent ls                          List active agents
  byspace agent wait <id> [--timeout <duration>]   Wait for an agent (alias: wait)
  byspace agent inspect <id>                Show agent status and usage
  byspace agent send <id> <prompt> [--behavior interrupt|queue|steer] [--no-wait]
  byspace agent stop <id> | queue <id>
  byspace agent withdraw <id> <message-id> | promote <id> <message-id> [--behavior interrupt|steer]
  byspace agent logs <id>                   Show the latest timeline page
  byspace workspace ls [--background]       List active workspaces
  byspace workspace create [options]        Create a managed, local or worktree workspace
  byspace workspace rename <id> <title> | --reset
  byspace workspace setup <id>              Run an approved worktree setup
  byspace workspace archive <id> [--force]  Archive a workspace
  byspace project ls                        List registered projects
  byspace project create [path]             Register an existing directory
  byspace project rename <id> <name> | --reset
  byspace project delete <id> [--force]    Remove a project and archive its workspaces
  byspace access status | ls                 Show access, accounts and devices
  byspace access invite --add-device owner   Authorize your first browser or device
  byspace access invite --account <name> [--role collaborator|owner] [--expires 24h]
  byspace access invite --add-device <accountId> [--expires 30m]
  byspace access revoke <invitationId|credentialId|accountId>
  byspace daemon reload                      Reload config.json
  byspace daemon restart [--timeout seconds]
  byspace daemon stop [--timeout seconds] [--force]
  byspace relay [--listen host:port] [--allow-origin https://host]
    Run a standalone Relay in the foreground on loopback (default 127.0.0.1:8787).

Use -v or --version to print the version. Project and workspace ls options:
` + listHelp + `
Use --home <directory> or BYSPACE_HOME to select an installation. Use --json for
structured output. Web and relay are off for new installations. To enable Web,
run byspace daemon config set features.webUi.enabled true and start or restart.
`

func printResult(w io.Writer, o options, out result) error {
	if o.agentWait() {
		return writeDirectoryRows(w, o, []listColumn{{"AGENT ID", "agentId", 12}, {"STATUS", "status", 12}, {"MESSAGE", "message", 40}}, []listRow{{out["agentId"], out["status"], out["message"]}})
	}
	if o.workspaceMutation() {
		cols := workspaceColumns
		row := workspaceListRow(out)
		if o.args[0] == "rename" {
			cols = []listColumn{workspaceColumns[0], {"TITLE", "title", 30}}
			row = listRow{out["workspaceId"], out["title"]}
		} else if o.args[0] == "archive" {
			cols = []listColumn{workspaceColumns[0], {"STATUS", "status", 10}, {"ARCHIVED AT", "archivedAt", 26}}
			row = listRow{out["workspaceId"], out["status"], out["archivedAt"]}
			if o.format == "json" || o.format == "yaml" {
				for _, key := range []string{"removedDirectory", "directoryLeftBehind"} {
					if out[key] != nil {
						cols = append(cols, listColumn{"", key, 0})
						row = append(row, out[key])
					}
				}
			} else {
				left, _ := out["directoryLeftBehind"].(result)
				cols = append(cols, listColumn{"RETAINED PATH", "path", 48}, listColumn{"REASON", "reason", 48})
				row = append(row, left["path"], left["reason"])
			}
		} else if o.args[0] == "setup" {
			cols = []listColumn{workspaceColumns[0], {"STATUS", "status", 18}}
			row = listRow{out["workspaceId"], out["status"]}
		}
		return writeDirectoryRows(w, o, cols, []listRow{row})
	}
	if o.projectMutation() {
		return writeProjectResult(w, o, out)
	}
	if o.directoryList() && !o.raw {
		return writeDirectoryList(w, o, out["rows"].([]listRow))
	}
	if o.cmd == "usage" {
		return printUsage(w, o, out)
	}
	if o.json {
		return json.NewEncoder(w).Encode(out)
	}
	switch o.cmd {
	case "terminal":
		if lines, ok := out["lines"].([]any); ok {
			for _, line := range lines {
				fmt.Fprintln(w, line)
			}
			return nil
		}
		if terms, ok := out["terminals"].([]any); ok {
			for _, v := range terms {
				t := v.(result)
				fmt.Fprintln(w, t["id"], t["name"], t["cwd"])
			}
			return nil
		}
		if id, ok := out["id"].(string); ok {
			fmt.Fprintln(w, id)
		}
		return nil
	case "onboard", "start":
		label := "Started"
		if out["action"] == "already_running" {
			label = "Already running"
		}
		_, err := fmt.Fprintf(w, "%s: PID %v, listening on %s\nLogs: %s\n", label, out["pid"], out["listen"], out["logPath"])
		if err == nil && out["reload"] != nil {
			err = printResult(w, options{cmd: "reload"}, out["reload"].(result))
		}
		return err
	case "stop":
		_, err := fmt.Fprintf(w, "%s: %s\n", out["action"], out["home"])
		return err
	case "reload":
		fmt.Fprintln(w, "Configuration reloaded.")
		if paths, _ := out["restartRequiredPaths"].([]any); len(paths) > 0 {
			fmt.Fprintln(w, "Warning: These changes require a daemon restart:")
			for _, p := range paths {
				fmt.Fprintln(w, " ", p)
			}
			fmt.Fprintln(w, "Run:", out["restartCommand"])
		}
		if paths, _ := out["overrideControlledPaths"].([]any); len(paths) > 0 {
			fmt.Fprintln(w, "Ignored (set by environment):", paths)
		}
		return nil
	case "status":
		keys := make([]string, 0, len(out))
		for key := range out {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			value, ok := out[key].(string)
			if !ok {
				b, _ := json.Marshal(out[key])
				value = string(b)
			}
			if _, err := fmt.Fprintf(w, "%s: %s\n", key, value); err != nil {
				return err
			}
		}
		return nil
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
