package cli

import (
	"context"
	"errors"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/local"
)

// Use the same local session and read requests as the workspace UI.
func localQuery(ctx context.Context, o options) (result, error) {
	req := result{"requestId": "local-query"}
	switch {
	case o.cmd == "provider" && len(o.args) == 2 && (o.args[0] == "review" || o.args[0] == "revoke"):
		return daemon.ProviderApproval(o.home, o.args[0], o.args[1], "")
	case o.cmd == "provider" && len(o.args) == 3 && o.args[0] == "approve":
		return daemon.ProviderApproval(o.home, o.args[0], o.args[1], o.args[2])
	case o.cmd == "worktree":
		dir := "."
		if len(o.args) == 3 && o.args[0] == "ls" && o.args[1] == "--cwd" {
			dir = o.args[2]
		} else if len(o.args) != 1 || o.args[0] != "ls" {
			return nil, errors.New("INVALID_OPTIONS: worktree ls [--cwd dir]")
		}
		cwd, err := local.SelectedDirectory(dir)
		if err != nil {
			return nil, err
		}
		req["type"], req["cwd"] = "paseo_worktree_list_request", cwd
	case len(o.args) == 1 && o.args[0] == "ls":
		req["type"] = "get_providers_snapshot_request"
	case len(o.args) == 2 && o.args[0] == "models" && o.args[1] != "":
		req["type"], req["provider"] = "list_provider_models_request", o.args[1]
	default:
		return nil, errors.New("INVALID_OPTIONS: provider ls | models <id> | login <id> | review <id> | approve <id> <revision> | revoke <id>")
	}
	out, err := sessionCommand(ctx, o, req)
	if err != nil {
		return nil, err
	}
	if problem, ok := out["error"].(result); ok {
		message, _ := problem["message"].(string)
		return nil, errors.New("QUERY_FAILED: " + message)
	}
	if o.args[0] == "models" && out["models"] == nil {
		return nil, errors.New("MODELS_UNAVAILABLE: No model catalog reported by " + o.args[1])
	}
	delete(out, "requestId")
	delete(out, "type")
	return out, nil
}
