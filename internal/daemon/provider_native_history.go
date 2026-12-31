package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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

func (o *openCodeConnection) history(handle string) (result, []historyItem, error) {
	var rows []any
	if e := o.call("/session", nil, &rows); e != nil {
		return nil, nil, e
	}
	var sessions []any
	for _, raw := range rows {
		s := object(raw)
		id := str(s["id"])
		if !openCodeID.MatchString(id) || s["directory"] != o.cwd || s["parentID"] != nil {
			continue
		}
		if id == handle {
			var entries []any
			if e := o.call("/session/"+id+"/message", nil, &entries); e != nil {
				return nil, nil, e
			}
			var items []historyItem
			for _, entry := range entries {
				row := object(entry)
				info := object(row["info"])
				if info["sessionID"] != id {
					return nil, nil, errors.New("OpenCode history session mismatch")
				}
				items = nativeMessage(items, str(info["role"]), row["parts"])
			}
			return nil, items, nil
		}
		stamp, _ := object(s["time"])["updated"].(float64)
		sessions = append(sessions, result{"id": id, "cwd": o.cwd, "preview": str(s["title"]), "updatedAt": stamp / 1000})
	}
	if handle != "" {
		return nil, nil, errors.New("OpenCode session unavailable")
	}
	return result{"data": sessions}, nil, nil
}

// Scan only the provider's private transcript tree. Client handles are
// identities matched against validated records, never paths to open.
// Show all passes a snapshot of active directory keys to the same bounded scan.
func localToolHistory(ctx context.Context, home, provider, cwd, handle string, scope map[string]bool) (result, []historyItem, string, error) {
	if scope != nil && (provider != "pi" || handle != "" || cwd != "") {
		return nil, nil, "", errors.New("Invalid history scope")
	}
	if provider == "pi" {
		if st, err := os.Lstat(home); err == nil && !st.IsDir() {
			return nil, nil, "", errors.New("Provider history inaccessible")
		}
	}
	base := filepath.Join("."+provider, "agent", "sessions")
	if provider == "claude" {
		base = filepath.Join(".claude", "projects")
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
	file := ""
	remaining := int64(128 << 20)
	n := 0
	e = fs.WalkDir(root.FS(), filepath.ToSlash(base), func(path string, d fs.DirEntry, e error) error {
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
		id, title, items := transcriptMessages(f, provider, func(path string) bool {
			if scope != nil {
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
			if provider != "claude" {
				file = filepath.Join(home, name)
			}
		}
		entry := result{"id": id, "title": title, "cwd": rowCwd, "preview": items[0].text, "updatedAt": float64(st.ModTime().Unix())}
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
	return result{"data": rows}, found, file, nil
}

func transcriptMessages(f *os.File, provider string, matches func(string) bool) (string, string, []historyItem) {
	var title string
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 65536), 16<<20)
	var items []historyItem
	id, leaf := "", ""
	entries := map[string]result{}
	for scan.Scan() {
		var row result
		if json.Unmarshal(scan.Bytes(), &row) != nil {
			return "", "", nil
		}
		if provider == "claude" {
			if row["type"] != "user" && row["type"] != "assistant" || row["isSidechain"] == true {
				continue
			}
			if !matches(str(row["cwd"])) || str(row["sessionId"]) == "" || id != "" && row["sessionId"] != id {
				return "", "", nil
			}
			id = str(row["sessionId"])
			items = nativeMessage(items, str(row["type"]), object(row["message"])["content"])
			continue
		}
		if provider == "pi" && row["type"] == "session_info" && row["autoTitle"] != true {
			if name := strings.TrimSpace(str(row["name"])); name != "" {
				title = name
			}
		}
		if row["type"] == "session" {
			if !matches(str(row["cwd"])) || id != "" {
				return "", "", nil
			}
			id = str(row["id"])
			continue
		}
		if key := str(row["id"]); key != "" {
			if entries[key] != nil {
				return "", "", nil
			}
			entries[key] = row
			leaf = key
		}
	}
	if scan.Err() != nil {
		return "", "", nil
	}
	// Pi/OMP transcripts can fork. Walk the active leaf back to the root.
	var chain []result
	for leaf != "" {
		row := entries[leaf]
		if row == nil {
			return "", "", nil
		}
		delete(entries, leaf)
		if row["type"] == "message" {
			chain = append(chain, object(row["message"]))
		}
		leaf = str(row["parentId"])
	}
	slices.Reverse(chain)
	for _, msg := range chain {
		items = nativeMessage(items, str(msg["role"]), msg["content"])
	}
	return id, title, items
}
