// Package agentlabels holds reserved agent labels.
package agentlabels

import "strings"

// Reserved daemon-owned agent label keys and prefixes.
const (
	// AutoArchiveLabel is the reserved label key that controls post-turn archival.
	AutoArchiveLabel = "byspace.auto-archive"
	// ScheduleLabelPrefix marks daemon-owned labels attached to scheduled run agents.
	ScheduleLabelPrefix = "byspace.schedule-"
	// ChiefMainSessionLabel marks the permanent, non-closable Chief main session.
	ChiefMainSessionLabel = "byspace.chief-main"
	// ChiefFollowAgentIDLabel records explicit follow-up without changing the Worker's parent.
	ChiefFollowAgentIDLabel = "byspace.chief-follow-agent-id"
	// ChiefSessionKeyLabel binds a Chief agent to its IM/gateway session key.
	ChiefSessionKeyLabel = "byspace.chief-session-key"
	// ChiefEphemeralSessionLabel marks a temporary scheduler session that is deleted after its turn.
	ChiefEphemeralSessionLabel = "byspace.chief-ephemeral"
	// ChiefNoToolsLabel marks a session that must run with no tools at all. The launcher enforces
	// it (empty active tool set plus a tool-call guard), so it is never a prompt instruction.
	ChiefNoToolsLabel = "byspace.chief-no-tools"
	// ChiefDreamSessionLabel marks a Dream run: a session narrowed to read, write and edit and
	// to the memory it may write. The launcher enforces it (narrowed active tool set plus a
	// tool-call guard), so it is never a prompt instruction.
	ChiefDreamSessionLabel = "byspace.chief-dream"
)

// IsReservedLabel reports whether a label key is daemon-owned and must not be set or cleared by clients.
func IsReservedLabel(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	return normalized == AutoArchiveLabel ||
		normalized == ChiefMainSessionLabel ||
		normalized == ChiefFollowAgentIDLabel ||
		normalized == ChiefSessionKeyLabel ||
		normalized == ChiefEphemeralSessionLabel ||
		normalized == ChiefNoToolsLabel ||
		normalized == ChiefDreamSessionLabel ||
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

// IsEphemeralSession reports whether an agent label map marks a throwaway Chief turn: the
// archiver, a Dream run or a temporary task. Such a record exists for one turn and is deleted
// afterwards, so it is not a conversation and no client may see it.
func IsEphemeralSession(labels map[string]string) bool {
	if len(labels) == 0 {
		return false
	}
	v := strings.ToLower(strings.TrimSpace(labels[ChiefEphemeralSessionLabel]))
	return v == "true" || v == "1"
}

// IsChiefSession reports whether an agent label map belongs to any Chief session: the main one,
// a side session bound to a session key, or a throwaway scheduler session. Every Chief session
// takes its instructions from the context region of its workspace, so the daemon hands none of
// them a system prompt on top of it.
func IsChiefSession(labels map[string]string) bool {
	if len(labels) == 0 {
		return false
	}
	if IsChiefMainSession(labels) {
		return true
	}
	if strings.TrimSpace(labels[ChiefSessionKeyLabel]) != "" {
		return true
	}
	for _, key := range []string{ChiefEphemeralSessionLabel, ChiefNoToolsLabel, ChiefDreamSessionLabel} {
		v := strings.ToLower(strings.TrimSpace(labels[key]))
		if v == "true" || v == "1" {
			return true
		}
	}
	return false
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
