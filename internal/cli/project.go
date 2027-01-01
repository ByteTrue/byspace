package cli

import (
	"context"

	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

var projectUsage = map[string]string{
	"create": "create [path]  Register a directory (default: current directory)",
	"rename": "rename <project-id> <name> | --reset  Set or clear a display name",
	"delete": "delete <project-id> [--force]  Remove a project and archive its workspaces",
}

func (o options) projectMutation() bool {
	return o.cmd == "project" && len(o.args) > 0 && projectUsage[o.args[0]] != ""
}

type directoryBlocked struct {
	code    string
	message string
	details result
}

func (e *directoryBlocked) Error() string { return e.code + ": " + e.message }

func projectCommand(ctx context.Context, o options) (result, error) {
	action, args := o.args[0], o.args[1:]
	if o.literal {
		return nil, errors.New("INVALID_OPTIONS: --string is not a project option")
	}
	usage := fmt.Errorf("INVALID_OPTIONS: Usage: byspace project %s", projectUsage[action])
	req := result{"requestId": "cli-project"}
	switch action {
	case "create":
		if len(args) > 1 {
			return nil, usage
		}
		path := "."
		if len(args) == 1 {
			path = args[0]
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("PROJECT_CREATE_FAILED: %w", err)
		}
		req["type"], req["cwd"] = "project.add.request", absolute
	case "rename":
		if len(args) < 1 || len(args) > 2 {
			return nil, usage
		}
		req["type"], req["projectId"] = "project.rename.request", args[0]
		if o.reset {
			if len(args) > 1 {
				return nil, errors.New("INVALID_OPTIONS: --reset cannot be combined with a name")
			}
			req["customName"] = nil
		} else {
			if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
				return nil, errors.New("MISSING_NAME: Project name cannot be empty")
			}
			req["customName"] = strings.TrimSpace(args[1])
		}
	case "delete":
		if len(args) != 1 {
			return nil, usage
		}
		req["type"], req["projectId"], req["force"] = "project.remove.request", args[0], o.force
	}
	reply, err := sessionCommand(ctx, o, req)
	if blocked, ok := reply["blocked"].([]any); ok && len(blocked) > 0 {
		var msg strings.Builder
		msg.WriteString("Project removal blocked:")
		for _, item := range blocked {
			w, _ := item.(result)
			warnings, _ := w["warnings"].([]any)
			for _, entry := range warnings {
				warning, _ := entry.(result)
				fmt.Fprintf(&msg, "\n  - %v: %v", w["workspaceId"], warning["message"])
			}
		}
		if err != nil {
			msg.WriteString("\n" + err.Error())
		}
		return nil, &directoryBlocked{"PROJECT_REMOVE_BLOCKED", msg.String(), result{"projectId": req["projectId"], "blocked": blocked}}
	}
	if err != nil {
		return nil, fmt.Errorf("PROJECT_%s_FAILED: %w", strings.ToUpper(action), err)
	}
	switch action {
	case "create":
		project, ok := reply["project"].(result)
		if !ok || project["projectId"] == nil {
			return nil, errors.New("PROJECT_CREATE_FAILED: missing project descriptor")
		}
		return result{"projectId": project["projectId"], "name": project["projectDisplayName"], "kind": project["projectKind"], "path": project["projectRootPath"]}, nil
	case "rename":
		if reply["accepted"] != true {
			return nil, errors.New("PROJECT_RENAME_FAILED: rename was not accepted")
		}
		return result{"projectId": args[0], "name": reply["customName"]}, nil
	default:
		if reply["accepted"] != true {
			return nil, errors.New("PROJECT_DELETE_FAILED: removal was not accepted")
		}
		return result{"projectId": args[0], "removedWorkspaceIds": reply["removedWorkspaceIds"]}, nil
	}
}

func writeProjectResult(w io.Writer, o options, data result) error {
	cols := projectColumns
	switch o.args[0] {
	case "rename":
		cols = []listColumn{projectColumns[0], {"NAME", "name", 30}}
	case "delete":
		cols = []listColumn{projectColumns[0], {"REMOVED WORKSPACES", "removedWorkspaceIds", 18}}
	}
	row := make(listRow, len(cols))
	for i, col := range cols {
		row[i] = data[col.key]
	}
	if ids, ok := data["removedWorkspaceIds"].([]any); ok && !o.json && o.format != "yaml" {
		row[1] = len(ids)
	}
	return writeDirectoryRows(w, o, cols, []listRow{row})
}
