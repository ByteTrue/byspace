package server

import (
	"encoding/json"
	"errors"
	"strings"
)

// A non-nil context means the workspace is waiting for its first Agent. Both
// create RPCs use this same shape; a standalone worktree has no pending turn.
type workspaceFirstAgent struct {
	Prompt      string
	Attachments []promptAttachment
}

func parseWorkspaceFirstAgent(raw json.RawMessage) (*workspaceFirstAgent, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var fields struct {
		Prompt      json.RawMessage `json:"prompt"`
		Attachments json.RawMessage `json:"attachments"`
	}
	invalid := errors.New("Invalid firstAgentContext")
	if raw[0] != '{' || json.Unmarshal(raw, &fields) != nil {
		return nil, invalid
	}
	first := &workspaceFirstAgent{}
	if p := fields.Prompt; len(p) != 0 && (p[0] != '"' || json.Unmarshal(p, &first.Prompt) != nil) {
		return nil, invalid
	}
	if a := fields.Attachments; len(a) != 0 && (a[0] != '[' || json.Unmarshal(a, &first.Attachments) != nil) {
		return nil, invalid
	}
	for i := range first.Attachments {
		att := &first.Attachments[i]
		switch att.Type {
		case "forge_change_request", "forge_issue":
			if att.Forge == "" {
				att.Forge = "github"
			}
		case "text", "uploaded_file", "review":
		default:
			return nil, invalid
		}
	}
	return first, nil
}

func (first workspaceFirstAgent) namingSeed() string {
	var parts []string
	if strings.TrimSpace(first.Prompt) != "" {
		parts = append(parts, namingSeed(first.Prompt))
	}
	// Fork transcripts belong to the Agent, not the separate metadata model.
	attachments := make([]promptAttachment, 0, len(first.Attachments))
	for _, att := range first.Attachments {
		if strings.TrimSpace(att.ContextKind) != "chat_history" {
			attachments = append(attachments, att)
		}
	}
	if hints := strings.TrimSpace(appendAttachmentHints("", attachments)); hints != "" {
		parts = append(parts, "<attachments>\n"+hints+"\n</attachments>")
	}
	return strings.Join(parts, "\n\n")
}
