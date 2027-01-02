package daemon

import (
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"

	"github.com/ByteTrue/byspace/internal/config"
)

// ProviderApproval is a local CLI operation. No session request can write
// the grant. Review resolves a command without starting it or an installer.
func ProviderApproval(home, action, id, revision string) (result, error) {
	if !instanceName.MatchString(id) || id == "constructor" || id == "prototype" {
		return nil, invalid
	}
	key := "agents.approvedProviderCommands." + id
	if action == "review" {
		d, err := config.Read(home)
		if err != nil {
			return nil, err
		}
		return reviewProvider(home, d, id)
	}
	err := config.Edit(home, func(d config.Document) error {
		if action == "revoke" {
			return d.Set(key, nil, true)
		}
		if action != "approve" {
			return invalid
		}
		review, err := reviewProvider(home, d, id)
		if err != nil {
			return err
		}
		if revision != review["revision"] {
			return errors.New("PROVIDER_CHANGED: Review the current provider command again")
		}
		return d.Set(key, result{"path": review["path"], "command": review["command"]}, false)
	})
	if err != nil {
		return nil, err
	}
	return result{"provider": id, "approved": action == "approve", "restartRequired": true, "message": "Restart this BySpace daemon to apply the change."}, nil
}

func reviewProvider(home string, d config.Document, id string) (result, error) {
	raw, _ := d.Get("agents.providers")
	a := access{home: home}
	a.sessions.instances = object(raw)
	_, cfg, ok := a.resolveTool(id)
	if a.validCodexInstance(id) {
		cfg = a.codexConfig(id)
		ok = true
	}
	if !ok || !stringList(cfg["command"]) || len(array(cfg["command"])) == 0 {
		return nil, errors.New("NO_CUSTOM_COMMAND: No custom command configured for this provider")
	}
	if len(object(cfg["env"])) != 0 {
		return nil, errors.New("LOCAL_CONFIGURATION_REQUIRED: Review environment overrides in the host configuration. CLI approval only supports commands without environment overrides.")
	}
	command := array(cfg["command"])
	path, err := exec.LookPath(str(command[0]))
	if err != nil || !filepath.IsAbs(path) {
		return nil, errors.New("CLI_NOT_FOUND: Install the provider CLI on this host or configure its absolute path, then review again")
	}
	review := result{"provider": id, "path": path, "command": command, "extends": cfg["extends"]}
	b, err := json.Marshal(review)
	if err != nil {
		return nil, err
	}
	rev := digest(string(b))
	review["revision"] = rev
	review["message"] = "Review the executable and every argument. Package runners may install software. Only if trusted, run byspace provider approve " + id + " " + rev + " on this installation."
	return review, nil
}
