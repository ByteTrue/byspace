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

// Only expose frontmatter from Markdown prompts inside the selected provider
// directory. Do not follow a prompt directory or file symlink to another home.
func promptCommands(home string) []result {
	if home == "" {
		home = os.Getenv("CODEX_HOME")
		if home == "" {
			root, err := os.UserHomeDir()
			if err != nil {
				return nil
			}
			home = filepath.Join(root, ".codex")
		}
	}
	if !filepath.IsAbs(home) {
		return nil
	}
	dir := filepath.Join(home, "prompts")
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return nil
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil
	}
	defer root.Close()
	entries, e := os.ReadDir(dir)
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

// The draft cannot choose an arbitrary path to query. Only an established
// managed session can ask its own provider to enumerate workspace skills.
func (a *access) sessionCommands(p *peer, agent, out result) {
	provider := str(agent["provider"])
	cwd := str(agent["cwd"])
	home, e := a.codexDir(provider)
	if e != nil {
		out["error"] = e.Error()
		p.emit("list_commands_response", out)
		return
	}
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		ctx, cancel := context.WithTimeout(a.sessions.ctx, 10*time.Second)
		defer cancel()
		c, e := startCodex(ctx, home, cwd, false)
		commands := out["commands"].([]result)
		if e == nil {
			defer c.close()
			if c.supportsGoals() {
				commands = append(commands, command("goal", "Set, pause, resume, or clear the agent's goal", "[<objective>|pause|resume|clear]", "command"))
			}
			reply, err := c.request("skills/list", result{"cwds": []string{cwd}}, nil)
			if err == nil {
				for _, entry := range array(reply["data"]) {
					if object(entry)["cwd"] != cwd {
						continue
					}
					for _, raw := range array(object(entry)["skills"]) {
						skill := object(raw)
						if skill["enabled"] == true && str(skill["name"]) != "" && !slices.Contains(skillIndex, str(skill["name"])) {
							commands = append(commands, command(str(skill["name"]), str(skill["description"]), "", "skill"))
						}
					}
				}
			}
			commands = append(commands, promptCommands(home)...)
		} else {
			out["error"] = e.Error()
		}
		slices.SortFunc(commands, func(a, b result) int { return strings.Compare(str(a["name"]), str(b["name"])) })
		out["commands"] = commands
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.peers[p] && a.caller(p).can("daemon.read") && a.caller(p).can("workspace.read") && a.activeWorkspace(agent) {
			p.emit("list_commands_response", out)
		}
	}()
}

// A slash command addresses the user's existing thread. It is not another
// model prompt. Delegation never authorizes goal changes or compaction.
func (c *codexProcess) userCommand(thread, text string, delegated bool) (string, error) {
	name, arg, _ := strings.Cut(strings.TrimSpace(text), " ")
	if name != "/compact" && name != "/goal" {
		return "", nil
	}
	if delegated {
		return "", errors.New("Agent messages cannot issue user commands")
	}
	params := result{"threadId": thread}
	method, status := "thread/compact/start", "Compaction requested."
	if name == "/goal" {
		if !c.supportsGoals() {
			return "", errors.New("Goal commands unavailable")
		}
		method = "thread/goal/set"
		params["origin"] = "user"
		switch strings.TrimSpace(arg) {
		case "":
			return "Usage: /goal <objective>|pause|resume|clear", nil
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
	_, e := c.request(method, params, nil)
	return status, e
}
