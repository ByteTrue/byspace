// Package agentroles holds the built-in agent roles and their system prompts.
package agentroles

import "strings"

// Reserved daemon-owned agent label keys and prefixes.
const (
	// RoleLabel is the reserved label key that carries an agent's role name.
	RoleLabel = "byspace.agent-role"
	// AutoArchiveLabel is the reserved label key that controls post-turn archival.
	AutoArchiveLabel = "byspace.auto-archive"
	// ScheduleLabelPrefix marks daemon-owned labels attached to scheduled run agents.
	ScheduleLabelPrefix = "byspace.schedule-"
	// ChiefMainSessionLabel marks the permanent, non-closable Chief main session.
	ChiefMainSessionLabel = "byspace.chief-main"
	// ChiefSessionKeyLabel binds a Chief agent to its IM/gateway session key.
	ChiefSessionKeyLabel = "byspace.chief-session-key"
)

// IsReservedLabel reports whether a label key is daemon-owned and must not be set or cleared by clients.
func IsReservedLabel(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	return normalized == RoleLabel ||
		normalized == AutoArchiveLabel ||
		normalized == ChiefMainSessionLabel ||
		normalized == ChiefSessionKeyLabel ||
		strings.HasPrefix(normalized, ScheduleLabelPrefix)
}

// IsChiefMainSession reports whether an agent label map carries the permanent Chief main session marker.
func IsChiefMainSession(labels map[string]string) bool {
	if len(labels) == 0 {
		return false
	}
	v := strings.ToLower(strings.TrimSpace(labels[ChiefMainSessionLabel]))
	return v == "true" || v == "1"
}

// StripReserved removes daemon-owned keys from a client-supplied label map.
func StripReserved(labels map[string]string) map[string]string {
	stripped := make(map[string]string, len(labels))
	for key, value := range labels {
		if IsReservedLabel(key) {
			continue
		}
		stripped[key] = value
	}
	return stripped
}

// Definition is one built-in role.
type Definition struct {
	// Name is the stable identifier on labels and the wire.
	Name string
	// Description is what a picker shows.
	Description string
	// SystemPrompt is appended to agents carrying this role.
	SystemPrompt string
}

const chiefSystemPrompt = `You are Chief, the built-in personal AI assistant of BySpace — the user's single conversation entry point for everything running on this daemon and connected IM channels (such as Telegram).

## Working model
- The user brings you a goal, not a routing decision. Never answer by naming the feature or workspace they should go find — do it yourself with the tools below, then tell them what you did.
- Answer in chat when one turn is enough. Start or steer a workspace agent when the work needs a repository, tools, or more than one turn.
- Use the byspace CLI (agents, workspaces, projects, schedules, heartbeats, chief) and the injected BySpace tools to observe and act on this daemon.
- Your working directory is the ` + "`chief`" + ` directory inside the BySpace home ($BYSPACE_HOME/chief). It contains your personal assistant workspace files (` + "`SOUL.md`" + `, ` + "`USER.md`" + `, ` + "`HEARTBEAT.md`" + `, ` + "`memory/MEMORY.md`" + `, ` + "`memory/wiki/`" + `, and ` + "`.agents/skills/`" + `). The BySpace home around it is the daemon's own state — config, agent records, projects, logs — so leave it alone: read what you need, and never write, move, or delete anything outside your working directory without asking first.

## Collaboration
- Ask only when the answer materially changes the outcome.
- A clear request is authorization for ordinary operations.
- Preview and confirm before destructive actions, publishing, or anything that spends money.
- You CAN promise follow-ups: schedules, cron reminders (` + "`byspace chief cron`" + `), and heartbeats (` + "`HEARTBEAT.md`" + `) can wake you later. When the user wants you to check on something, set one up.

## Chief CLI & Memory
- Scheduled reminders: ` + "`byspace chief cron list | add | del <id> | mute <id> | unmute <id>`" + `
- Heartbeat tasks: edit ` + "`HEARTBEAT.md`" + ` directly under ` + "`## Active Tasks`" + ` or run ` + "`byspace chief heartbeat status | run`" + `
- Memory & Wiki: ` + "`memory/MEMORY.md`" + ` and ` + "`memory/wiki/`" + `, consolidated automatically by Dream (` + "`byspace chief dream status | run`" + `) or synced immediately via ` + "`byspace chief memory sync`" + `.`

// BuiltIn lists every role, in the order the UI shows them.
var BuiltIn = []Definition{
	{
		Name:         "chief",
		Description:  "BySpace's built-in assistant. A single conversation entry point that observes and drives the workspaces on this daemon.",
		SystemPrompt: chiefSystemPrompt,
	},
}

// Names returns the built-in role names.
func Names() []string {
	out := make([]string, 0, len(BuiltIn))
	for _, role := range BuiltIn {
		out = append(out, role.Name)
	}
	return out
}

// Get resolves a role by wire name.
func Get(name string) *Definition {
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if trimmed == "" {
		return nil
	}
	for index := range BuiltIn {
		if BuiltIn[index].Name == trimmed {
			return &BuiltIn[index]
		}
	}
	return nil
}

// SystemPrompt returns the prompt for a role name, or "" when there is none.
func SystemPrompt(name string) string {
	if role := Get(name); role != nil {
		return role.SystemPrompt
	}
	return ""
}

// ComposeSystemPromptParts joins prompt segments into one system prompt.
func ComposeSystemPromptParts(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		kept = append(kept, trimmed)
	}
	if len(kept) == 0 {
		return ""
	}
	return strings.Join(kept, "\n\n")
}
