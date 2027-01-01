package daemon

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var commandVersion = regexp.MustCompile(`(?:^|[/ ])([0-9]+)\.([0-9]+)\.[0-9]+`)

func (c *codexProcess) supportsGoals() bool {
	match := commandVersion.FindStringSubmatch(c.version)
	if match == nil {
		return false
	}
	major, _ := strconv.Atoi(match[1])
	minor, _ := strconv.Atoi(match[2])
	return major > 0 || minor >= 128
}
func command(name, description, hint, kind string) result {
	return result{"name": name, "description": description, "argumentHint": hint, "kind": kind}
}

func effectiveCodexHome(home string) string {
	if home == "" {
		home = os.Getenv("CODEX_HOME")
		if home == "" {
			root, err := os.UserHomeDir()
			if err != nil {
				return ""
			}
			home = filepath.Join(root, ".codex")
		}
	}
	return home
}

func promptRoot(home string) *os.Root {
	home = effectiveCodexHome(home)
	if !filepath.IsAbs(home) {
		return nil
	}
	dir := filepath.Join(home, "prompts")
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return nil
	}
	root, _ := os.OpenRoot(dir)
	return root
}

func promptCommands(home string) []result {
	root := promptRoot(home)
	if root == nil {
		return nil
	}
	defer root.Close()
	entries, e := os.ReadDir(root.Name())
	if e != nil {
		return nil
	}
	var commands []result
	for _, entry := range entries {
		name, md := strings.CutSuffix(entry.Name(), ".md")
		if !md || name == "" || !entry.Type().IsRegular() {
			continue
		}
		file, e := root.Open(entry.Name())
		if e != nil {
			continue
		}
		scan := bufio.NewScanner(file)
		desc, hint := "Custom prompt", ""
		if scan.Scan() && scan.Text() == "---" {
			for lines := 0; lines < 32 && scan.Scan() && scan.Text() != "---"; lines++ {
				k, v, _ := strings.Cut(scan.Text(), ":")
				v = strings.Trim(strings.TrimSpace(v), "\"'")
				switch k {
				case "description":
					desc = v
				case "argument-hint", "argument_hint":
					hint = v
				}
			}
		}
		file.Close()
		commands = append(commands, command("prompts:"+name, desc, hint, "command"))
		if len(commands) >= 256 {
			break
		}
	}
	return commands
}

// A new chat can list commands before it has a session. Never launch a
// provider for a peer-supplied path outside the registered project roots.
func (a *access) commandDraftAllowed(p *peer, path string) bool {
	cwd := filepath.FromSlash(path)
	if !filepath.IsAbs(cwd) || p.account != a.data.Accounts[0].ID || !a.caller(p).can("workspace.write") {
		return false
	}
	var exists bool
	return a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM workspaces WHERE cwd=? AND archived IS NULL UNION ALL SELECT 1 FROM projects WHERE root=?)", cwd, cwd).Scan(&exists) == nil && exists
}

func (a *access) sessionCommands(p *peer, agent, draft, out result) {
	config := agent
	if config == nil {
		config = draft
	}
	provider := str(config["provider"])
	cwd := filepath.FromSlash(str(config["cwd"]))
	launch, e := a.providerLaunch(provider)
	if e != nil {
		if len(array(agent["providerCommands"])) == 0 {
			out["error"] = e.Error()
		}
		p.emit("list_commands_response", out)
		return
	}
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		ctx, cancel := context.WithTimeout(a.sessions.ctx, 10*time.Second)
		defer cancel()
		c, e := launch(ctx, cwd, nil)
		commands := out["commands"].([]result)
		if e == nil {
			defer c.close()
		}
		if e == nil && c.protocol != "" {
			var fresh []result
			fresh, e = c.discoverNativeCommands()
			if e == nil {
				commands = fresh
			}
		} else if e == nil {
			if c.supportsGoals() {
				commands = append(commands, command("goal", "Set, pause, resume, or clear the agent's goal", "[<objective>|pause|resume|clear]", "command"))
			}
			for _, skill := range c.workspaceSkills(cwd) {
				if !slices.Contains(skillIndex, str(skill["name"])) {
					commands = append(commands, command(str(skill["name"]), str(skill["description"]), "", "skill"))
				}
			}
			commands = append(commands, promptCommands(c.home)...)
		}
		if e != nil && len(array(agent["providerCommands"])) == 0 {
			out["error"] = e.Error()
		}
		slices.SortFunc(commands, func(a, b result) int { return strings.Compare(str(a["name"]), str(b["name"])) })
		out["commands"] = commands
		a.mu.Lock()
		defer a.mu.Unlock()
		if !a.peers[p] {
			return
		}
		if !a.caller(p).can("daemon.read") || !a.caller(p).can("workspace.read") || agent != nil && !a.activeWorkspace(agent) || agent == nil && !a.commandDraftAllowed(p, cwd) {
			out["commands"], out["error"] = []result{}, "Workspace unavailable"
		}
		p.emit("list_commands_response", out)
	}()
}

// A slash command addresses the user's existing thread. It is not another
// model prompt. Delegation never authorizes goal changes or compaction.
func (c *codexProcess) userCommand(thread, text string, delegated bool) (string, error) {
	if c.protocol == "pi" || c.protocol == "omp" {
		return c.piAutoCompact(text)
	}
	method, params, status, err := c.codexCommandFrame(thread, text, delegated)
	if method != "" && err == nil {
		_, err = c.request(method, params, nil)
	}
	return status, err
}

func (c *codexProcess) codexCommandFrame(thread, text string, delegated bool) (string, result, string, error) {
	name, arg := slashCommandParts(text)
	if name != "/compact" && name != "/goal" {
		return "", nil, "", nil
	}
	if delegated {
		return "", nil, "", errors.New("Agent messages cannot issue user commands")
	}
	params := result{"threadId": thread}
	method, status := "thread/compact/start", "Compaction requested."
	if name == "/goal" {
		if !c.supportsGoals() {
			return "", nil, "", errors.New("Goal commands unavailable")
		}
		method = "thread/goal/set"
		params["origin"] = "user"
		switch strings.TrimSpace(arg) {
		case "":
			return "", nil, "Usage: /goal <objective>|pause|resume|clear", nil
		case "clear":
			method, status = "thread/goal/clear", "Goal cleared."
		case "pause":
			params["status"], status = "paused", "Goal paused."
		case "resume":
			params["status"], status = "active", "Goal resumed."
		default:
			params["objective"], params["status"], status = arg, "active", "Goal set: "+arg
		}
	}
	return method, params, status, nil
}
