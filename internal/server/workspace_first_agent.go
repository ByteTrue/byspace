package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strings"
)

const (
	defaultAttachmentForge           = "github"
	attachmentKindForgeChangeRequest = "forge_change_request"
	attachmentKindForgeIssue         = "forge_issue"
	attachmentKindText               = "text"
	attachmentKindReview             = "review"
	attachmentKindUploadedFile       = "uploaded_file"
)

// promptAttachmentPolicies is the single kind/default-forge policy shared by wire
// validation and attachment rendering. An empty mimeType accepts any string.
type promptAttachmentPolicy struct {
	mimeType     string
	defaultForge string
	fields       []string
}

var promptAttachmentPolicies = map[string]promptAttachmentPolicy{
	attachmentKindForgeChangeRequest: {
		mimeType:     "application/byspace-forge-change-request",
		defaultForge: defaultAttachmentForge,
		fields:       []string{"type", "mimeType", "forge", "number", "title", "url", "body", "projectPath", "baseRefName", "headRefName"},
	},
	attachmentKindForgeIssue: {
		mimeType:     "application/byspace-forge-issue",
		defaultForge: defaultAttachmentForge,
		fields:       []string{"type", "mimeType", "forge", "number", "title", "url", "body", "projectPath"},
	},
	attachmentKindText: {
		mimeType: "text/plain",
		fields:   []string{"type", "mimeType", "contextKind", "title", "text"},
	},
	attachmentKindReview: {
		mimeType: "application/byspace-review",
		fields:   []string{"type", "mimeType", "cwd", "mode", "baseRef", "comments"},
	},
	attachmentKindUploadedFile: {
		fields: []string{"type", "id", "fileName", "mimeType", "size", "path"},
	},
}

func applyPromptAttachmentPolicy(att *promptAttachment) bool {
	policy, ok := promptAttachmentPolicies[att.Type]
	if !ok {
		return false
	}
	if policy.defaultForge != "" && att.Forge == "" {
		att.Forge = policy.defaultForge
	}
	return true
}

// A non-nil context means the workspace is waiting for its first Agent. Both
// create RPCs use this same shape; a standalone worktree has no pending turn.
type workspaceFirstAgent struct {
	Prompt      string
	Attachments []promptAttachment
}

type firstAgentJSONObject map[string]json.RawMessage

func parseFirstAgentJSONObject(raw json.RawMessage) (firstAgentJSONObject, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(trimmed, &fields) != nil {
		return nil, false
	}
	return firstAgentJSONObject(fields), true
}

func parseFirstAgentJSONString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var value string
	if json.Unmarshal(trimmed, &value) != nil {
		return "", false
	}
	return value, true
}

func isFirstAgentJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func parseFirstAgentJSONInt(raw json.RawMessage, min int) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || isFirstAgentJSONNull(trimmed) {
		return 0, false
	}
	var value float64
	maxInt := float64(int(^uint(0) >> 1))
	if json.Unmarshal(trimmed, &value) != nil || math.IsInf(value, 0) || math.IsNaN(value) ||
		math.Trunc(value) != value || value < float64(min) || value > float64(1<<53-1) || value > maxInt {
		return 0, false
	}
	return int(value), true
}

func canonicalizeFirstAgentJSONNumbers(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return raw
	}
	switch trimmed[0] {
	case '{':
		var fields map[string]json.RawMessage
		if json.Unmarshal(trimmed, &fields) != nil {
			return trimmed
		}
		for key, value := range fields {
			fields[key] = canonicalizeFirstAgentJSONNumbers(value)
		}
		if encoded, err := json.Marshal(fields); err == nil {
			return encoded
		}
	case '[':
		var values []json.RawMessage
		if json.Unmarshal(trimmed, &values) != nil {
			return trimmed
		}
		for index, value := range values {
			values[index] = canonicalizeFirstAgentJSONNumbers(value)
		}
		if encoded, err := json.Marshal(values); err == nil {
			return encoded
		}
	default:
		if trimmed[0] == '-' || (trimmed[0] >= '0' && trimmed[0] <= '9') {
			var value float64
			maxInt := float64(int(^uint(0) >> 1))
			if json.Unmarshal(trimmed, &value) == nil && !math.IsInf(value, 0) && !math.IsNaN(value) &&
				math.Trunc(value) == value && math.Abs(value) <= float64(1<<53-1) && math.Abs(value) <= maxInt {
				if encoded, err := json.Marshal(int(value)); err == nil {
					return encoded
				}
			}
		}
	}
	return trimmed
}

func firstAgentRequiredString(fields firstAgentJSONObject, key string) (string, bool) {
	raw, ok := fields[key]
	if !ok {
		return "", false
	}
	return parseFirstAgentJSONString(raw)
}

func firstAgentOptionalString(fields firstAgentJSONObject, key string) (string, bool) {
	raw, ok := fields[key]
	if !ok {
		return "", true
	}
	return parseFirstAgentJSONString(raw)
}

func firstAgentOptionalNullableString(fields firstAgentJSONObject, key string) (string, bool) {
	raw, ok := fields[key]
	if !ok {
		return "", true
	}
	if isFirstAgentJSONNull(raw) {
		return "", true
	}
	return parseFirstAgentJSONString(raw)
}

func firstAgentRequiredInt(fields firstAgentJSONObject, key string, min int) (int, bool) {
	raw, ok := fields[key]
	if !ok {
		return 0, false
	}
	return parseFirstAgentJSONInt(raw, min)
}

func firstAgentRequiredArray(fields firstAgentJSONObject, key string) ([]json.RawMessage, bool) {
	raw, ok := fields[key]
	if !ok {
		return nil, false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, false
	}
	var items []json.RawMessage
	if json.Unmarshal(trimmed, &items) != nil {
		return nil, false
	}
	return items, true
}

func firstAgentRequiredObject(fields firstAgentJSONObject, key string) (firstAgentJSONObject, bool) {
	raw, ok := fields[key]
	if !ok {
		return nil, false
	}
	return parseFirstAgentJSONObject(raw)
}

func firstAgentOptionalObject(fields firstAgentJSONObject, key string) (firstAgentJSONObject, bool, bool) {
	raw, ok := fields[key]
	if !ok {
		return nil, false, true
	}
	obj, valid := parseFirstAgentJSONObject(raw)
	if !valid {
		return nil, false, false
	}
	return obj, true, true
}

func validateForgeAttachmentFields(fields firstAgentJSONObject, changeRequest bool) bool {
	if _, ok := firstAgentOptionalString(fields, "forge"); !ok {
		return false
	}
	if _, ok := firstAgentRequiredInt(fields, "number", 1); !ok {
		return false
	}
	if _, ok := firstAgentRequiredString(fields, "title"); !ok {
		return false
	}
	if _, ok := firstAgentRequiredString(fields, "url"); !ok {
		return false
	}
	if _, ok := firstAgentOptionalNullableString(fields, "body"); !ok {
		return false
	}
	if _, ok := firstAgentOptionalString(fields, "projectPath"); !ok {
		return false
	}
	if changeRequest {
		if _, ok := firstAgentOptionalNullableString(fields, "baseRefName"); !ok {
			return false
		}
		if _, ok := firstAgentOptionalNullableString(fields, "headRefName"); !ok {
			return false
		}
	}
	return true
}

func validateTextAttachmentFields(fields firstAgentJSONObject) bool {
	if _, ok := firstAgentOptionalString(fields, "contextKind"); !ok {
		return false
	}
	if _, ok := firstAgentOptionalNullableString(fields, "title"); !ok {
		return false
	}
	if _, ok := firstAgentRequiredString(fields, "text"); !ok {
		return false
	}
	externalResource, present, ok := firstAgentOptionalObject(fields, "externalResource")
	if !ok {
		return false
	}
	if !present {
		return true
	}
	for _, key := range [...]string{
		"provider", "providerLabel", "resourceType", "id", "identifier", "title", "url",
	} {
		if _, ok := firstAgentRequiredString(externalResource, key); !ok {
			return false
		}
	}
	return true
}

func validateReviewContextLine(fields firstAgentJSONObject) bool {
	oldLineNumber, ok := fields["oldLineNumber"]
	if !ok {
		return false
	}
	if !isFirstAgentJSONNull(oldLineNumber) {
		if _, valid := parseFirstAgentJSONInt(oldLineNumber, 1); !valid {
			return false
		}
	}
	newLineNumber, ok := fields["newLineNumber"]
	if !ok {
		return false
	}
	if !isFirstAgentJSONNull(newLineNumber) {
		if _, valid := parseFirstAgentJSONInt(newLineNumber, 1); !valid {
			return false
		}
	}
	lineType, ok := firstAgentRequiredString(fields, "type")
	if !ok || (lineType != "add" && lineType != "remove" && lineType != "context") {
		return false
	}
	_, ok = firstAgentRequiredString(fields, "content")
	return ok
}

func validateReviewContext(fields firstAgentJSONObject) bool {
	if _, ok := firstAgentRequiredString(fields, "hunkHeader"); !ok {
		return false
	}
	targetLine, ok := firstAgentRequiredObject(fields, "targetLine")
	if !ok || !validateReviewContextLine(targetLine) {
		return false
	}
	lines, ok := firstAgentRequiredArray(fields, "lines")
	if !ok {
		return false
	}
	for _, rawLine := range lines {
		line, valid := parseFirstAgentJSONObject(rawLine)
		if !valid || !validateReviewContextLine(line) {
			return false
		}
	}
	return true
}

func validateReviewComment(fields firstAgentJSONObject) bool {
	if _, ok := firstAgentRequiredString(fields, "filePath"); !ok {
		return false
	}
	side, ok := firstAgentRequiredString(fields, "side")
	if !ok || (side != "old" && side != "new") {
		return false
	}
	if _, ok := firstAgentRequiredInt(fields, "lineNumber", 1); !ok {
		return false
	}
	if _, ok := firstAgentRequiredString(fields, "body"); !ok {
		return false
	}
	contextFields, ok := firstAgentRequiredObject(fields, "context")
	return ok && validateReviewContext(contextFields)
}

func validateReviewAttachmentFields(fields firstAgentJSONObject) bool {
	if _, ok := firstAgentRequiredString(fields, "cwd"); !ok {
		return false
	}
	mode, ok := firstAgentRequiredString(fields, "mode")
	if !ok || (mode != "uncommitted" && mode != "base") {
		return false
	}
	if _, ok := firstAgentOptionalNullableString(fields, "baseRef"); !ok {
		return false
	}
	comments, ok := firstAgentRequiredArray(fields, "comments")
	if !ok {
		return false
	}
	for _, rawComment := range comments {
		comment, valid := parseFirstAgentJSONObject(rawComment)
		if !valid || !validateReviewComment(comment) {
			return false
		}
	}
	return true
}

func validateUploadedFileAttachmentFields(fields firstAgentJSONObject) bool {
	if _, ok := firstAgentRequiredString(fields, "id"); !ok {
		return false
	}
	if _, ok := firstAgentRequiredString(fields, "fileName"); !ok {
		return false
	}
	if _, ok := firstAgentRequiredString(fields, "path"); !ok {
		return false
	}
	_, ok := firstAgentRequiredInt(fields, "size", 0)
	return ok
}

func validatePromptAttachmentFields(fields firstAgentJSONObject) (promptAttachmentPolicy, bool) {
	attachmentType, ok := firstAgentRequiredString(fields, "type")
	if !ok {
		return promptAttachmentPolicy{}, false
	}
	policy, ok := promptAttachmentPolicies[attachmentType]
	if !ok {
		return promptAttachmentPolicy{}, false
	}
	mimeType, ok := firstAgentRequiredString(fields, "mimeType")
	if !ok || (policy.mimeType != "" && mimeType != policy.mimeType) {
		return promptAttachmentPolicy{}, false
	}
	var valid bool
	switch attachmentType {
	case attachmentKindForgeChangeRequest:
		valid = validateForgeAttachmentFields(fields, true)
	case attachmentKindForgeIssue:
		valid = validateForgeAttachmentFields(fields, false)
	case attachmentKindText:
		valid = validateTextAttachmentFields(fields)
	case attachmentKindReview:
		valid = validateReviewAttachmentFields(fields)
	case attachmentKindUploadedFile:
		valid = validateUploadedFileAttachmentFields(fields)
	}
	return policy, valid
}

func parseFirstAgentAttachment(raw json.RawMessage) (promptAttachment, bool) {
	fields, ok := parseFirstAgentJSONObject(raw)
	if !ok {
		return promptAttachment{}, false
	}
	policy, ok := validatePromptAttachmentFields(fields)
	if !ok {
		return promptAttachment{}, false
	}
	filtered := make(map[string]json.RawMessage, len(policy.fields))
	for _, key := range policy.fields {
		if value, present := fields[key]; present {
			filtered[key] = value
		}
	}
	for key, value := range filtered {
		filtered[key] = canonicalizeFirstAgentJSONNumbers(value)
	}
	encoded, err := json.Marshal(filtered)
	if err != nil {
		return promptAttachment{}, false
	}
	var att promptAttachment
	if json.Unmarshal(encoded, &att) != nil || !applyPromptAttachmentPolicy(&att) {
		return promptAttachment{}, false
	}
	return att, true
}

func parseWorkspaceFirstAgent(raw json.RawMessage) (*workspaceFirstAgent, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	invalid := errors.New("Invalid firstAgentContext")
	fields, ok := parseFirstAgentJSONObject(raw)
	if !ok {
		return nil, invalid
	}
	first := &workspaceFirstAgent{}
	if prompt, valid := firstAgentOptionalString(fields, "prompt"); valid {
		first.Prompt = prompt
	} else {
		return nil, invalid
	}
	if _, present := fields["attachments"]; present {
		items, valid := firstAgentRequiredArray(fields, "attachments")
		if !valid {
			return nil, invalid
		}
		first.Attachments = make([]promptAttachment, 0, len(items))
		for _, rawAttachment := range items {
			attachment, valid := parseFirstAgentAttachment(rawAttachment)
			if !valid {
				return nil, invalid
			}
			first.Attachments = append(first.Attachments, attachment)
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
