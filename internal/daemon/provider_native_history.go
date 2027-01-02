package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

func nativeMessage(items []historyItem, role string, content any) []historyItem {
	if role != "user" && role != "assistant" {
		return items
	}
	text := str(content)
	for _, block := range array(content) {
		if object(block)["type"] == "text" {
			text += str(object(block)["text"])
		}
	}
	if text == "" {
		return items
	}
	turn := newAgentID()
	if role == "assistant" && len(items) > 0 {
		turn = items[len(items)-1].turn
	}
	return append(items, historyItem{turn: turn, id: newAgentID(), text: text, kind: role + "_message"})
}

func historyModel(provider, id string) string {
	provider, id = strings.TrimSpace(provider), strings.TrimSpace(id)
	if provider == "" || id == "" {
		return ""
	}
	return provider + "/" + id
}

func openCodeImportConfig(session result) result {
	m := object(session["model"])
	return result{"title": str(session["title"]), "mode": str(session["agent"]), "model": historyModel(str(m["providerID"]), str(m["id"]))}
}

func (o *openCodeConnection) history(handle string, all bool) (result, []historyItem, error) {
	if all && handle != "" {
		return nil, nil, errors.New("Cannot import without an exact workspace")
	}
	if err := o.detectVersion(); err != nil {
		return nil, nil, err
	}
	if o.v2 {
		return o.historyV2(handle, all)
	}
	var rows []any
	path := "/session"
	if all {
		path += "?limit=500"
	}
	if e := o.call(path, nil, &rows); e != nil {
		return nil, nil, e
	}
	var sessions []any
	for _, raw := range rows {
		s := object(raw)
		id := str(s["id"])
		dir := filepath.FromSlash(str(s["directory"]))
		if !openCodeID.MatchString(id) || dir == "" || !all && dir != o.cwd || s["parentID"] != nil || object(s["time"])["archived"] != nil {
			continue
		}
		if id == handle {
			var entries []any
			if e := o.call("/session/"+id+"/message", nil, &entries); e != nil {
				return nil, nil, e
			}
			var items []historyItem
			config := openCodeImportConfig(s)
			for _, entry := range entries {
				row := object(entry)
				info := object(row["info"])
				if info["sessionID"] != id {
					return nil, nil, errors.New("OpenCode history session mismatch")
				}
				if str(config["mode"]) == "" {
					config["mode"] = str(info["agent"])
				}
				if str(config["model"]) == "" {
					m := object(info["model"])
					if m == nil {
						m = info
					}
					config["model"] = historyModel(str(m["providerID"]), str(m["modelID"]))
				}
				items = nativeMessage(items, str(info["role"]), row["parts"])
			}
			return result{"config": config}, items, nil
		}
		stamp, _ := object(s["time"])["updated"].(float64)
		sessions = append(sessions, result{"id": id, "cwd": dir, "preview": str(s["title"]), "updatedAt": stamp / 1000})
	}
	if handle != "" {
		return nil, nil, errors.New("OpenCode session unavailable")
	}
	return result{"data": sessions}, nil, nil
}

var ompProfileName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
var ompReservedName = regexp.MustCompile(`^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\.|$)`)

func ompProfile() string {
	profile, ok := os.LookupEnv("OMP_PROFILE")
	if !ok {
		profile = os.Getenv("PI_PROFILE")
	}
	if profile = strings.TrimSpace(profile); profile == "default" {
		return ""
	}
	return profile
}

func ompSessionBase(platform, agent string) string {
	base, profile := os.Getenv("XDG_DATA_HOME"), ompProfile()
	if base == "" || (platform != "linux" && platform != "darwin") || (profile == "" && strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")) != "") {
		return agent
	}
	root := filepath.Join(base, "omp")
	if profile != "" {
		root = filepath.Join(root, "profiles", profile)
	}
	if info, err := os.Stat(root); err == nil && info.IsDir() {
		return root
	}
	return agent
}

func piConfigPath(home, p string) (string, error) {
	if p == "~" {
		return home, nil
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:]), nil
	}
	return filepath.Abs(p)
}

func piProfileDir(provider, home string) (string, error) {
	agent := os.Getenv("PI_CODING_AGENT_DIR")
	if strings.TrimSpace(agent) == "" {
		agent = ""
	}
	if provider == "omp" {
		profile := ompProfile()
		root := filepath.Join(home, ".omp")
		if cfg := os.Getenv("PI_CONFIG_DIR"); cfg != "" {
			root = filepath.Join(home, cfg)
		}
		if profile != "" {
			if !ompProfileName.MatchString(profile) || strings.HasSuffix(profile, ".") || ompReservedName.MatchString(profile) || !filepath.IsLocal(profile) {
				return "", errors.New("Invalid OMP profile")
			}
			agent = filepath.Join(root, "profiles", profile, "agent")
		} else if agent == "" {
			agent = filepath.Join(root, "agent")
		}
	}
	if agent == "" {
		agent = filepath.Join(home, "."+provider, "agent")
	}

	return piConfigPath(home, agent)
}

// Keep transcript discovery and resume scoped to the same account as the CLI.
// A workspace must not be able to redirect an import to an unrelated directory.
func configuredTranscriptRoot(id string, cfg result, home string) (string, error) {
	if path := customDirectory(cfg); id == "claude" && path != "" {
		return filepath.Join(path, "projects"), nil
	}
	return transcriptRoot(id, isolatedTool(cfg), home)
}

func transcriptRoot(provider string, isolated bool, managed string) (string, error) {
	if isolated {
		if provider == "claude" {
			return filepath.Join(managed, ".claude", "projects"), nil
		}
		return filepath.Join(managed, "."+provider, "agent", "sessions"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if provider == "claude" {
		dir := os.Getenv("CLAUDE_CONFIG_DIR")
		if dir == "" {
			dir = filepath.Join(home, ".claude")
		}
		return filepath.Abs(filepath.Join(dir, "projects"))
	}
	if dir := os.Getenv("PI_CODING_AGENT_SESSION_DIR"); strings.TrimSpace(dir) != "" {
		return piConfigPath(home, dir)
	}
	agent, err := piProfileDir(provider, home)
	if err != nil {
		return "", err
	}
	settings := filepath.Join(agent, "settings.json")
	if info, e := os.Stat(settings); e == nil && info.Mode().IsRegular() {
		if f, e := os.Open(settings); e == nil {
			defer f.Close()
			var cfg struct{ SessionDir string }
			if json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&cfg) == nil && strings.TrimSpace(cfg.SessionDir) != "" {
				return piConfigPath(home, cfg.SessionDir)
			}
		}
	}
	if provider == "omp" {
		agent = ompSessionBase(runtime.GOOS, agent)
	}
	return filepath.Join(agent, "sessions"), nil
}

func hasLocalTranscripts(provider string) bool {
	return provider == "pi" || provider == "omp" || provider == "claude"
}

// Scan only the provider's private transcript tree. Client handles are
// identities matched against validated records, never paths to open.
// Show all passes a snapshot of active directory keys to the same bounded scan.
func localToolHistory(ctx context.Context, home, provider, cwd, handle string, scope map[string]bool) (result, []historyItem, string, error) {
	if scope != nil && (!hasLocalTranscripts(provider) || handle != "" || cwd != "") {
		return nil, nil, "", errors.New("Invalid history scope")
	}
	if st, err := os.Lstat(home); err == nil && !st.IsDir() {
		return nil, nil, "", errors.New("Provider history inaccessible")
	}
	root, e := os.OpenRoot(home)
	if errors.Is(e, fs.ErrNotExist) {
		return result{"data": []any{}}, nil, "", nil
	}
	if e != nil {
		return nil, nil, "", errors.New("Provider history inaccessible")
	}
	defer root.Close()
	var rows []any
	var found []historyItem
	var config result
	file := ""
	remaining := int64(128 << 20)
	n := 0
	e = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, e error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e != nil {
			if errors.Is(e, fs.ErrNotExist) {
				return nil
			}
			return e
		}
		n++
		if n > 8192 {
			return errors.New("Provider history limit exceeded")
		}
		if d.IsDir() || !d.Type().IsRegular() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		name := filepath.FromSlash(path)
		if provider == "claude" && !agentUUID.MatchString(strings.TrimSuffix(d.Name(), ".jsonl")) {
			return nil
		}
		info, e := d.Info()
		if e != nil || !info.Mode().IsRegular() || info.Size() > 32<<20 {
			return nil
		}
		if remaining -= info.Size(); remaining < 0 {
			return errors.New("Provider history limit exceeded")
		}
		f, e := root.Open(name)
		if e != nil {
			return e
		}
		defer f.Close()
		st, e := f.Stat()
		if e != nil || !os.SameFile(info, st) || !singleFileLink(f, st) {
			return nil
		}
		rowCwd := cwd
		id, settings, items := transcriptMessages(f, provider, func(path string) bool {
			if scope != nil && rowCwd == "" {
				if !scope[path] {
					return false
				}
				rowCwd = path
			}
			return path != "" && path == rowCwd
		})
		if id == "" || len(items) == 0 {
			return nil
		}
		if provider == "claude" && id+".jsonl" != d.Name() {
			return nil
		}
		if id == handle {
			if found != nil {
				return errors.New("Ambiguous provider history")
			}
			found = items
			config = settings
			if provider != "claude" {
				file = filepath.Join(home, name)
			}
		}
		entry := result{"id": id, "title": str(settings["title"]), "cwd": rowCwd, "preview": items[0].text, "updatedAt": float64(st.ModTime().Unix())}
		if provider == "pi" {
			first, last := "", ""
			for _, item := range items {
				if item.kind == "user_message" {
					if first == "" {
						first = item.text
					}
					last = item.text
				}
			}
			preview := func(s string) string {
				s = strings.Join(strings.Fields(s), " ")
				n := 0
				for i := range s {
					if n == 160 {
						return s[:i]
					}
					n++
				}
				return s
			}
			entry["firstPreview"], entry["lastPreview"] = preview(first), preview(last)
		}
		rows = append(rows, entry)
		return nil
	})
	if e != nil {
		return nil, nil, "", errors.New("Cannot read provider history")
	}
	if handle != "" && found == nil {
		return nil, nil, "", errors.New("No matching session in this workspace")
	}
	slices.SortStableFunc(rows, func(a, b any) int { return int(object(b)["updatedAt"].(float64) - object(a)["updatedAt"].(float64)) })
	return result{"data": rows, "config": config}, found, file, nil
}

func transcriptMessages(f *os.File, provider string, matches func(string) bool) (string, result, []historyItem) {
	config := result{}
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 65536), 16<<20)
	var items []historyItem
	id, leaf := "", ""
	entries := map[string]result{}
	for scan.Scan() {
		var row result
		if json.Unmarshal(scan.Bytes(), &row) != nil {
			return "", nil, nil
		}
		if provider == "claude" {
			if row["type"] == "custom-title" {
				config["title"] = strings.TrimSpace(str(row["customTitle"]))
			}
			if row["type"] != "user" && row["type"] != "assistant" || row["isSidechain"] == true {
				continue
			}
			if !matches(str(row["cwd"])) || str(row["sessionId"]) == "" || id != "" && row["sessionId"] != id {
				return "", nil, nil
			}
			id = str(row["sessionId"])
			items = nativeMessage(items, str(row["type"]), object(row["message"])["content"])
			continue
		}
		if row["type"] == "title" && provider == "omp" {
			if name := strings.TrimSpace(str(row["title"])); name != "" {
				config["title"] = name
			}
		}
		if row["type"] == "session_info" && row["autoTitle"] != true {
			if name := strings.TrimSpace(str(row["name"])); name != "" {
				config["title"] = name
			}
		}
		if row["type"] == "session" {
			if !matches(str(row["cwd"])) || id != "" {
				return "", nil, nil
			}
			id = str(row["id"])
			continue
		}
		if key := str(row["id"]); key != "" {
			if entries[key] != nil {
				return "", nil, nil
			}
			entries[key] = row
			leaf = key
		}
	}
	if scan.Err() != nil {
		return "", nil, nil
	}
	// Pi/OMP transcripts can fork. Walk the active leaf back to the root.
	var chain []result
	for leaf != "" {
		row := entries[leaf]
		if row == nil {
			return "", nil, nil
		}
		delete(entries, leaf)
		// The first recorded choice walking backwards is the active branch's latest.
		if config["model"] == nil {
			var model string
			switch row["type"] {
			case "model_change":
				model = historyModel(str(row["provider"]), str(row["modelId"]))
				if model == "" && provider == "omp" {
					model = strings.TrimSpace(str(row["model"]))
				}
			case "message":
				msg := object(row["message"])
				model = historyModel(str(msg["provider"]), str(msg["model"]))
			}
			if model != "" {
				config["model"] = model
			}
		}
		if row["type"] == "thinking_level_change" && config["thinking"] == nil {
			if level := strings.TrimSpace(str(row["thinkingLevel"])); level != "" {
				config["thinking"] = level
			}
		}
		if row["type"] == "message" {
			chain = append(chain, object(row["message"]))
		}
		leaf = str(row["parentId"])
	}
	slices.Reverse(chain)
	for _, msg := range chain {
		items = nativeMessage(items, str(msg["role"]), msg["content"])
	}
	return id, config, items
}
