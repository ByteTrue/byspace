package daemon

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Count projected rows, including rows that do not contribute text. The
// visible view omits retired branches and combines updates to the same item.
func (a *access) agentActivity(s result, limit int) (result, error) {
	if limit <= 0 {
		limit = 200
	}
	id := str(s["id"])
	var total int
	if err := a.db.QueryRow("SELECT count(*) FROM visible_rows WHERE agent=?", id).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := a.db.Query("SELECT json_extract(entry,'$.item') FROM visible_rows WHERE agent=? ORDER BY anchor DESC LIMIT ?", id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var lines []string
	shown, remaining := 0, 1<<20
	for rows.Next() {
		var raw []byte
		var item result
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		text := activityText(item)
		if len(text) > remaining {
			if shown == 0 {
				return nil, fmt.Errorf("activity exceeds output limit")
			}
			break
		}
		shown++
		if text != "" {
			lines = append(lines, text)
			remaining -= len(text) + 1
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	slices.Reverse(lines)
	if len(lines) == 0 {
		lines = append(lines, "No activity to display.")
	}
	noun := "activities"
	if total == 1 {
		noun = "activity"
	}
	header := fmt.Sprintf("Showing all %d %s", total, noun)
	if shown < total {
		header = fmt.Sprintf("Showing %d of %d %s (limited to %d)", shown, total, noun, min(limit, shown))
	}
	return result{"agentId": id, "currentModeId": s["currentModeId"], "updateCount": total, "content": header + "\n\n" + strings.Join(lines, "\n")}, nil
}

func activityText(item result) string {
	text := strings.TrimSpace(str(item["text"]))
	switch item["type"] {
	case "user_message":
		return "[User] " + text
	case "assistant_message":
		return text
	case "reasoning":
		if text != "" {
			return "[Thought] " + text
		}
	case "tool_call":
		detail := object(item["detail"])
		summary := str(detail["command"])
		if summary == "" {
			summary = str(detail["path"])
		}
		if summary == "" {
			summary = str(detail["text"])
		}
		return strings.TrimSpace("[" + str(item["name"]) + "] " + notificationExcerpt(strings.Join(strings.Fields(summary), " "), 200))
	case "todo":
		lines := []string{"[Tasks]"}
		for _, v := range array(item["items"]) {
			task := object(v)
			mark := " "
			if task["completed"] == true {
				mark = "x"
			}
			lines = append(lines, "- ["+mark+"] "+str(task["text"]))
		}
		return strings.Join(lines, "\n")
	case "error":
		return "[Error] " + str(item["message"])
	case "compaction":
		if item["status"] == "completed" {
			return "[Compacted]"
		}
	case "provider_switch":
		return "[Switched provider: " + str(item["fromProvider"]) + " -> " + str(item["toProvider"]) + "]"
	}
	return ""
}
