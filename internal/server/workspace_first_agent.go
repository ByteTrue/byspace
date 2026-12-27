package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	protocoldto "github.com/ByteTrue/byspace/internal/protocol/protocoldto"
)

const (
	defaultAttachmentForge           = "github"
	attachmentKindForgeChangeRequest = "forge_change_request"
	attachmentKindForgeIssue         = "forge_issue"
	attachmentKindText               = "text"
	attachmentKindReview             = "review"
	attachmentKindUploadedFile       = "uploaded_file"
)

// applyPromptAttachmentPolicy only supplies the rendering default for callers that construct a
// promptAttachment directly. Wire requests are normalized by the generated FirstAgentContext
// contract before they reach this package, so there is no second structural field policy here.
func applyPromptAttachmentPolicy(att *promptAttachment) bool {
	switch att.Type {
	case attachmentKindForgeChangeRequest, attachmentKindForgeIssue:
		if att.Forge == "" {
			att.Forge = defaultAttachmentForge
		}
		return true
	case attachmentKindText, attachmentKindReview, attachmentKindUploadedFile:
		return true
	default:
		return false
	}
}

// A non-nil context means the workspace is waiting for its first Agent. Both
// create RPCs use this same shape; a standalone worktree has no pending turn.
type workspaceFirstAgent struct {
	Prompt      string
	Attachments []promptAttachment
}

func parseWorkspaceFirstAgent(raw json.RawMessage) (*workspaceFirstAgent, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	invalid := errors.New("Invalid firstAgentContext")
	normalized, err := protocoldto.ValidateProtocolType("FirstAgentContext", raw)
	if err != nil {
		return nil, invalid
	}
	var parsed struct {
		Prompt      string             `json:"prompt"`
		Attachments []promptAttachment `json:"attachments"`
	}
	if err := json.Unmarshal(normalized, &parsed); err != nil {
		return nil, invalid
	}
	return &workspaceFirstAgent{Prompt: parsed.Prompt, Attachments: parsed.Attachments}, nil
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
