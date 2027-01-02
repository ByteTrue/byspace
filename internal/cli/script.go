package cli

import (
	"context"
	"errors"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/local"
)

func runScript(ctx context.Context, o options) (result, error) {
	invalid := errors.New("INVALID_OPTIONS: use byspace script ls, start, stop, status, review, approve or revoke")
	if len(o.args) < 1 {
		return nil, invalid
	}
	r := daemon.AccessRequest{Type: "local.script", ScriptAction: o.args[0]}
	var args []string
	for i := 1; i < len(o.args); i++ {
		k := o.args[i]
		if k == "--cwd" || k == "--workspace" {
			i++
			if i == len(o.args) || o.args[i] == "" || r.Cwd != "" || r.WorkspaceID != "" {
				return nil, invalid
			}
			if k == "--cwd" {
				r.Cwd = o.args[i]
			} else {
				r.WorkspaceID = o.args[i]
			}
		} else {
			args = append(args, k)
		}
	}
	if r.WorkspaceID == "" {
		p, e := local.SelectedDirectory(r.Cwd)
		if e != nil {
			return nil, e
		}
		r.Cwd = p
	}
	if len(args) > 0 {
		r.ScriptName = args[0]
	}
	switch r.ScriptAction {
	case "ls":
		if len(args) != 0 {
			return nil, invalid
		}
	case "start", "stop", "status":
		if len(args) != 1 {
			return nil, invalid
		}
	case "review", "approve", "revoke":
		if r.WorkspaceID != "" || len(args) != 1 && r.ScriptAction != "approve" || r.ScriptAction == "approve" && len(args) != 2 {
			return nil, invalid
		}
		revision := ""
		if len(args) == 2 {
			revision = args[1]
		}
		return daemon.ScriptGrant(o.home, r.Cwd, r.ScriptName, r.ScriptAction, revision)
	default:
		return nil, invalid
	}
	return daemon.Access(ctx, o.home, r)
}
