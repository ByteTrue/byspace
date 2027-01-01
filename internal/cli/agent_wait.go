package cli

import (
	"crypto/rand"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

func (o options) agentWait() bool { return o.cmd == "agent" && len(o.args) > 0 && o.args[0] == "wait" }

var waitDuration = regexp.MustCompile("^([0-9]+|([0-9]+[smhd])+)$")

func parseWaitDuration(value string) time.Duration {
	value = strings.TrimSpace(value)
	if !waitDuration.MatchString(value) {
		return 0
	}
	if value[len(value)-1] <= '9' {
		value += "s"
	}
	const maxSeconds = (1<<63 - 1) / int64(time.Second)
	var total, n int64
	for _, ch := range value {
		if ch >= '0' && ch <= '9' {
			n = n*10 + int64(ch-'0')
			if n > maxSeconds {
				return 0
			}
			continue
		}
		total += n * map[rune]int64{'s': 1, 'm': 60, 'h': 3600, 'd': 86400}[ch]
		if total > maxSeconds {
			return 0
		}
		n = 0
	}
	return time.Duration(total) * time.Second
}

type waitCall func(result, time.Duration) (result, error)

// Each call has a bounded transport deadline. Only surface timeout after
// the user-specified duration, renewing the wait indefinitely by default.
func waitForFinish(o options, req result, call waitCall) (result, error) {
	id := o.args[1]
	until := time.Now().Add(o.timeout)
	var reply result
	for {
		budget := 30 * time.Second
		if o.timeout > 0 {
			budget = min(budget, max(time.Millisecond, time.Until(until)))
		}
		req["timeoutMs"] = budget.Milliseconds()
		req["requestId"] = rand.Text()
		req["agentId"] = id
		var err error
		reply, err = call(req, budget+5*time.Second)
		if err != nil {
			return nil, fmt.Errorf("WAIT_FAILED: Failed to wait for agent: %w", err)
		}
		final, _ := reply["final"].(result)
		if resolved, _ := final["id"].(string); resolved != "" {
			id = resolved
		}
		if reply["status"] != "timeout" || o.timeout > 0 && time.Until(until) < time.Millisecond {
			break
		}
	}
	status, _ := reply["status"].(string)
	msg := ""
	switch status {
	case "timeout":
		seconds := int64(o.timeout / time.Second)
		unit := "seconds"
		if seconds == 1 {
			unit = "second"
		}
		msg = fmt.Sprintf("Agent did not finish within %d %s. Run `byspace wait %s` again to keep waiting.", seconds, unit, id)
	case "idle":
		msg = "Agent is idle."
	case "permission":
		msg = "Agent is waiting for permission"
		final, _ := reply["final"].(result)
		permissions, _ := final["pendingPermissions"].([]any)
		if len(permissions) > 0 {
			first, _ := permissions[0].(result)
			if kind, _ := first["kind"].(string); kind != "" {
				msg += ": " + kind
			}
		}
	case "error":
		msg, _ = reply["error"].(string)
		if reply["final"] == nil {
			if msg == "" {
				msg = "Agent not found: " + id
			}
			return nil, &commandFailure{"AGENT_NOT_FOUND", msg, "Use `byspace agent ls` to list available agents"}
		}
		if msg == "" {
			msg = "Agent finished with error"
		}
	default:
		return nil, errors.New("WAIT_FAILED: Invalid wait-for-finish response")
	}
	if status == "idle" || status == "timeout" {
		page, err := call(result{"type": "fetch_agent_timeline_request", "agentId": id, "requestId": rand.Text(), "limit": 5}, 2*time.Second)
		if err == nil {
			if entries, ok := page["entries"].([]any); ok {
				msg += "\nLast 5 activity items:\n" + waitActivity(entries)
			}
		}
	}
	return result{"agentId": id, "status": status, "message": msg}, nil
}

func waitActivity(entries []any) string {
	var lines []string
	for _, v := range entries[max(0, len(entries)-5):] {
		entry, _ := v.(result)
		item, _ := entry["item"].(result)
		text, _ := item["text"].(string)
		text = strings.TrimSpace(text)
		switch item["type"] {
		case "user_message":
			lines = append(lines, "[User] "+text)
		case "assistant_message", "reasoning":
			if text != "" {
				if item["type"] == "reasoning" {
					text = "[Thought] " + text
				}
				lines = append(lines, text)
			}
		case "error", "notification":
			lines = append(lines, fmt.Sprint("[Error] ", item["message"]))
		case "compaction":
			if item["status"] == "completed" {
				lines = append(lines, "[Compacted]")
			}
		case "provider_switch":
			lines = append(lines, fmt.Sprintf("[Switched provider: %v -> %v]", item["fromProvider"], item["toProvider"]))
		case "todo":
			lines = append(lines, "[Tasks]")
			tasks, _ := item["items"].([]any)
			for _, task := range tasks {
				row, _ := task.(result)
				box := "[ ]"
				if row["completed"] == true {
					box = "[x]"
				}
				lines = append(lines, fmt.Sprint("- ", box, " ", row["text"]))
			}
		case "tool_call":
			lines = append(lines, fmt.Sprintf("[%v]", item["name"]))
		}
	}
	if len(lines) == 0 {
		return "No activity to display."
	}
	return strings.Join(lines, "\n")
}
