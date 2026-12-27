package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/naming"
	"github.com/coder/websocket"
)

const (
	firstAgentCreateWorktreeOp  = "workspace.worktree.create.request"
	firstAgentWorkspaceCreateOp = "workspace.create.request"
	firstAgentPromptCanary      = "TOP-SECRET-first-agent-prompt"
)

func firstAgentRequestFor(operation, repo, slug, requestID string, contextValue any) map[string]any {
	request := map[string]any{
		"type":              operation,
		"requestId":         requestID,
		"firstAgentContext": contextValue,
	}
	if operation == firstAgentWorkspaceCreateOp {
		request["source"] = map[string]any{
			"kind":         "worktree",
			"cwd":          repo,
			"worktreeSlug": slug,
			"action":       "branch-off",
		}
		return request
	}
	request["cwd"] = repo
	request["worktreeSlug"] = slug
	request["action"] = "branch-off"
	return request
}

func sendFirstAgentRequest(t *testing.T, ctx context.Context, ws *websocket.Conn, operation string, request map[string]any) map[string]any {
	t.Helper()
	sendSessionFrame(t, ctx, ws, request)
	if operation == firstAgentWorkspaceCreateOp {
		return readUntilSessionType(t, ctx, ws, "workspace.create.response", "")
	}
	return readUntilSessionType(t, ctx, ws, "workspace.worktree.create.response", "")
}

func firstAgentAttachmentContext(attachment any) map[string]any {
	return map[string]any{
		"prompt":      firstAgentPromptCanary,
		"attachments": []any{attachment},
	}
}

func mutateAttachment(base func() map[string]any, mutate func(map[string]any)) map[string]any {
	attachment := base()
	mutate(attachment)
	return attachment
}

func deleteAttachmentField(key string) func(map[string]any) {
	return func(attachment map[string]any) {
		delete(attachment, key)
	}
}

func setAttachmentField(key string, value any) func(map[string]any) {
	return func(attachment map[string]any) {
		attachment[key] = value
	}
}

func validForgeChangeRequestFixture() map[string]any {
	return map[string]any{
		"type":     "forge_change_request",
		"mimeType": "application/byspace-forge-change-request",
		"number":   7,
		"title":    "Fix checkout",
		"url":      "https://example.test/pr/7",
	}
}

func validForgeIssueFixture() map[string]any {
	return map[string]any{
		"type":     "forge_issue",
		"mimeType": "application/byspace-forge-issue",
		"number":   3,
		"title":    "Issue title",
		"url":      "https://example.test/issue/3",
	}
}

func validTextAttachmentFixture() map[string]any {
	return map[string]any{
		"type":     "text",
		"mimeType": "text/plain",
		"text":     "inspect this",
	}
}

func validUploadedFileAttachmentFixture() map[string]any {
	return map[string]any{
		"type":     "uploaded_file",
		"id":       "upload_1",
		"fileName": "screenshot.png",
		"mimeType": "image/png",
		"size":     2048,
		"path":     "/tmp/uploads/screenshot.png",
	}
}

func validReviewLineFixture() map[string]any {
	return map[string]any{
		"oldLineNumber": nil,
		"newLineNumber": 1,
		"type":          "add",
		"content":       "x",
	}
}

func validReviewCommentFixture() map[string]any {
	return map[string]any{
		"filePath":   "a.go",
		"side":       "new",
		"lineNumber": 1,
		"body":       "look",
		"context": map[string]any{
			"hunkHeader": "@@ -1 +1 @@",
			"targetLine": validReviewLineFixture(),
			"lines":      []any{validReviewLineFixture()},
		},
	}
}

func validReviewAttachmentFixture() map[string]any {
	return map[string]any{
		"type":     "review",
		"mimeType": "application/byspace-review",
		"cwd":      "/repo",
		"mode":     "uncommitted",
		"comments": []any{validReviewCommentFixture()},
	}
}

func withReviewComment(mutate func(map[string]any)) map[string]any {
	attachment := validReviewAttachmentFixture()
	mutate(attachment["comments"].([]any)[0].(map[string]any))
	return attachment
}

func withReviewContext(mutate func(map[string]any)) map[string]any {
	return withReviewComment(func(comment map[string]any) {
		mutate(comment["context"].(map[string]any))
	})
}

func withReviewTargetLine(mutate func(map[string]any)) map[string]any {
	return withReviewContext(func(contextValue map[string]any) {
		mutate(contextValue["targetLine"].(map[string]any))
	})
}

func withReviewLine(mutate func(map[string]any)) map[string]any {
	return withReviewContext(func(contextValue map[string]any) {
		mutate(contextValue["lines"].([]any)[0].(map[string]any))
	})
}

func invalidFirstAgentCases() []struct {
	name    string
	context any
} {
	return []struct {
		name    string
		context any
	}{
		{name: "context null", context: nil},
		{name: "context string", context: "not-an-object"},
		{name: "context array", context: []any{}},
		{name: "context prompt wrong type", context: map[string]any{"prompt": 7}},
		{name: "context prompt null", context: map[string]any{"prompt": nil}},
		{name: "context attachments null", context: map[string]any{"prompt": firstAgentPromptCanary, "attachments": nil}},
		{name: "context attachments object", context: map[string]any{"prompt": firstAgentPromptCanary, "attachments": map[string]any{"type": "text"}}},
		{name: "context attachment null element", context: map[string]any{"prompt": firstAgentPromptCanary, "attachments": []any{nil}}},
		{name: "context attachment scalar element", context: map[string]any{"prompt": firstAgentPromptCanary, "attachments": []any{"text"}}},
		{name: "attachment unknown type", context: firstAgentAttachmentContext(map[string]any{"type": "future_attachment", "mimeType": "application/future"})},
		{name: "attachment missing type", context: firstAgentAttachmentContext(mutateAttachment(validTextAttachmentFixture, deleteAttachmentField("type")))},
		{name: "attachment type null", context: firstAgentAttachmentContext(mutateAttachment(validTextAttachmentFixture, setAttachmentField("type", nil)))},

		{name: "text missing mimeType", context: firstAgentAttachmentContext(mutateAttachment(validTextAttachmentFixture, deleteAttachmentField("mimeType")))},
		{name: "text wrong mimeType", context: firstAgentAttachmentContext(mutateAttachment(validTextAttachmentFixture, setAttachmentField("mimeType", "text/markdown")))},
		{name: "text mimeType null", context: firstAgentAttachmentContext(mutateAttachment(validTextAttachmentFixture, setAttachmentField("mimeType", nil)))},
		{name: "text missing text", context: firstAgentAttachmentContext(mutateAttachment(validTextAttachmentFixture, deleteAttachmentField("text")))},
		{name: "text text null", context: firstAgentAttachmentContext(mutateAttachment(validTextAttachmentFixture, setAttachmentField("text", nil)))},
		{name: "text text number", context: firstAgentAttachmentContext(mutateAttachment(validTextAttachmentFixture, setAttachmentField("text", 7)))},
		{name: "text contextKind null", context: firstAgentAttachmentContext(mutateAttachment(validTextAttachmentFixture, setAttachmentField("contextKind", nil)))},
		{name: "text title wrong type", context: firstAgentAttachmentContext(mutateAttachment(validTextAttachmentFixture, setAttachmentField("title", 7)))},
		{name: "text externalResource null", context: firstAgentAttachmentContext(mutateAttachment(validTextAttachmentFixture, setAttachmentField("externalResource", nil)))},
		{name: "text externalResource missing url", context: firstAgentAttachmentContext(mutateAttachment(validTextAttachmentFixture, setAttachmentField("externalResource", map[string]any{
			"provider": "linear", "providerLabel": "Linear issue", "resourceType": "issue",
			"id": "issue-1", "identifier": "ENG-1", "title": "Issue",
		})))},
		{name: "text externalResource wrong field type", context: firstAgentAttachmentContext(mutateAttachment(validTextAttachmentFixture, setAttachmentField("externalResource", map[string]any{
			"provider": "linear", "providerLabel": "Linear issue", "resourceType": "issue",
			"id": "issue-1", "identifier": "ENG-1", "title": "Issue", "url": 7,
		})))},

		{name: "change request missing number", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, deleteAttachmentField("number")))},
		{name: "change request number zero", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("number", 0)))},
		{name: "change request number negative", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("number", -1)))},
		{name: "change request number fractional", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("number", 1.5)))},
		{name: "change request number beyond JavaScript safe integer", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("number", float64(1<<53))))},
		{name: "change request number null", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("number", nil)))}, {name: "change request number string", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("number", "7")))},
		{name: "change request missing title", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, deleteAttachmentField("title")))},
		{name: "change request title null", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("title", nil)))},
		{name: "change request missing url", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, deleteAttachmentField("url")))},
		{name: "change request url number", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("url", 7)))},
		{name: "change request wrong mimeType", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("mimeType", "application/byspace-forge-issue")))},
		{name: "change request forge null", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("forge", nil)))},
		{name: "change request forge number", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("forge", 7)))},
		{name: "change request body wrong type", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("body", 7)))},
		{name: "change request projectPath null", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("projectPath", nil)))},
		{name: "change request baseRefName wrong type", context: firstAgentAttachmentContext(mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("baseRefName", 7)))},

		{name: "issue missing number", context: firstAgentAttachmentContext(mutateAttachment(validForgeIssueFixture, deleteAttachmentField("number")))},
		{name: "issue missing title", context: firstAgentAttachmentContext(mutateAttachment(validForgeIssueFixture, deleteAttachmentField("title")))},
		{name: "issue missing url", context: firstAgentAttachmentContext(mutateAttachment(validForgeIssueFixture, deleteAttachmentField("url")))},
		{name: "issue missing mimeType", context: firstAgentAttachmentContext(mutateAttachment(validForgeIssueFixture, deleteAttachmentField("mimeType")))},
		{name: "issue forge null", context: firstAgentAttachmentContext(mutateAttachment(validForgeIssueFixture, setAttachmentField("forge", nil)))},

		{name: "uploaded negative size", context: firstAgentAttachmentContext(mutateAttachment(validUploadedFileAttachmentFixture, setAttachmentField("size", -1)))},
		{name: "uploaded missing size", context: firstAgentAttachmentContext(mutateAttachment(validUploadedFileAttachmentFixture, deleteAttachmentField("size")))},
		{name: "uploaded size null", context: firstAgentAttachmentContext(mutateAttachment(validUploadedFileAttachmentFixture, setAttachmentField("size", nil)))},
		{name: "uploaded size fractional", context: firstAgentAttachmentContext(mutateAttachment(validUploadedFileAttachmentFixture, setAttachmentField("size", 1.5)))},
		{name: "uploaded size beyond JavaScript safe integer", context: firstAgentAttachmentContext(mutateAttachment(validUploadedFileAttachmentFixture, setAttachmentField("size", float64(1<<53))))}, {name: "uploaded size string", context: firstAgentAttachmentContext(mutateAttachment(validUploadedFileAttachmentFixture, setAttachmentField("size", "0")))},
		{name: "uploaded missing id", context: firstAgentAttachmentContext(mutateAttachment(validUploadedFileAttachmentFixture, deleteAttachmentField("id")))},
		{name: "uploaded id null", context: firstAgentAttachmentContext(mutateAttachment(validUploadedFileAttachmentFixture, setAttachmentField("id", nil)))},
		{name: "uploaded missing fileName", context: firstAgentAttachmentContext(mutateAttachment(validUploadedFileAttachmentFixture, deleteAttachmentField("fileName")))},
		{name: "uploaded fileName null", context: firstAgentAttachmentContext(mutateAttachment(validUploadedFileAttachmentFixture, setAttachmentField("fileName", nil)))},
		{name: "uploaded missing mimeType", context: firstAgentAttachmentContext(mutateAttachment(validUploadedFileAttachmentFixture, deleteAttachmentField("mimeType")))},
		{name: "uploaded mimeType null", context: firstAgentAttachmentContext(mutateAttachment(validUploadedFileAttachmentFixture, setAttachmentField("mimeType", nil)))},
		{name: "uploaded missing path", context: firstAgentAttachmentContext(mutateAttachment(validUploadedFileAttachmentFixture, deleteAttachmentField("path")))},
		{name: "uploaded path null", context: firstAgentAttachmentContext(mutateAttachment(validUploadedFileAttachmentFixture, setAttachmentField("path", nil)))},

		{name: "review missing mimeType", context: firstAgentAttachmentContext(mutateAttachment(validReviewAttachmentFixture, deleteAttachmentField("mimeType")))},
		{name: "review wrong mimeType", context: firstAgentAttachmentContext(mutateAttachment(validReviewAttachmentFixture, setAttachmentField("mimeType", "application/byspace-forge-change-request")))},
		{name: "review missing cwd", context: firstAgentAttachmentContext(mutateAttachment(validReviewAttachmentFixture, deleteAttachmentField("cwd")))},
		{name: "review cwd null", context: firstAgentAttachmentContext(mutateAttachment(validReviewAttachmentFixture, setAttachmentField("cwd", nil)))},
		{name: "review missing mode", context: firstAgentAttachmentContext(mutateAttachment(validReviewAttachmentFixture, deleteAttachmentField("mode")))},
		{name: "review mode null", context: firstAgentAttachmentContext(mutateAttachment(validReviewAttachmentFixture, setAttachmentField("mode", nil)))},
		{name: "review bogus mode", context: firstAgentAttachmentContext(mutateAttachment(validReviewAttachmentFixture, setAttachmentField("mode", "staged")))},
		{name: "review missing comments", context: firstAgentAttachmentContext(mutateAttachment(validReviewAttachmentFixture, deleteAttachmentField("comments")))},
		{name: "review comments null", context: firstAgentAttachmentContext(mutateAttachment(validReviewAttachmentFixture, setAttachmentField("comments", nil)))},
		{name: "review comments object", context: firstAgentAttachmentContext(mutateAttachment(validReviewAttachmentFixture, setAttachmentField("comments", map[string]any{})))},
		{name: "review comment missing filePath", context: firstAgentAttachmentContext(withReviewComment(func(comment map[string]any) { delete(comment, "filePath") }))},
		{name: "review comment filePath null", context: firstAgentAttachmentContext(withReviewComment(func(comment map[string]any) { comment["filePath"] = nil }))},
		{name: "review comment side bogus", context: firstAgentAttachmentContext(withReviewComment(func(comment map[string]any) { comment["side"] = "both" }))},
		{name: "review comment lineNumber zero", context: firstAgentAttachmentContext(withReviewComment(func(comment map[string]any) { comment["lineNumber"] = 0 }))},
		{name: "review comment lineNumber fractional", context: firstAgentAttachmentContext(withReviewComment(func(comment map[string]any) { comment["lineNumber"] = 1.5 }))},
		{name: "review comment lineNumber null", context: firstAgentAttachmentContext(withReviewComment(func(comment map[string]any) { comment["lineNumber"] = nil }))},
		{name: "review comment missing body", context: firstAgentAttachmentContext(withReviewComment(func(comment map[string]any) { delete(comment, "body") }))},
		{name: "review comment missing context", context: firstAgentAttachmentContext(withReviewComment(func(comment map[string]any) { delete(comment, "context") }))},
		{name: "review comment context null", context: firstAgentAttachmentContext(withReviewComment(func(comment map[string]any) { comment["context"] = nil }))},
		{name: "review context missing hunkHeader", context: firstAgentAttachmentContext(withReviewContext(func(contextValue map[string]any) { delete(contextValue, "hunkHeader") }))},
		{name: "review context hunkHeader null", context: firstAgentAttachmentContext(withReviewContext(func(contextValue map[string]any) { contextValue["hunkHeader"] = nil }))},
		{name: "review context missing targetLine", context: firstAgentAttachmentContext(withReviewContext(func(contextValue map[string]any) { delete(contextValue, "targetLine") }))},
		{name: "review context targetLine null", context: firstAgentAttachmentContext(withReviewContext(func(contextValue map[string]any) { contextValue["targetLine"] = nil }))},
		{name: "review context missing lines", context: firstAgentAttachmentContext(withReviewContext(func(contextValue map[string]any) { delete(contextValue, "lines") }))},
		{name: "review context lines null", context: firstAgentAttachmentContext(withReviewContext(func(contextValue map[string]any) { contextValue["lines"] = nil }))},
		{name: "review targetLine missing oldLineNumber", context: firstAgentAttachmentContext(withReviewTargetLine(func(line map[string]any) { delete(line, "oldLineNumber") }))},
		{name: "review targetLine oldLineNumber zero", context: firstAgentAttachmentContext(withReviewTargetLine(func(line map[string]any) { line["oldLineNumber"] = 0 }))},
		{name: "review targetLine oldLineNumber fractional", context: firstAgentAttachmentContext(withReviewTargetLine(func(line map[string]any) { line["oldLineNumber"] = 1.5 }))},
		{name: "review targetLine newLineNumber zero", context: firstAgentAttachmentContext(withReviewTargetLine(func(line map[string]any) { line["newLineNumber"] = 0 }))},
		{name: "review targetLine bogus type", context: firstAgentAttachmentContext(withReviewTargetLine(func(line map[string]any) { line["type"] = "changed" }))},
		{name: "review targetLine missing content", context: firstAgentAttachmentContext(withReviewTargetLine(func(line map[string]any) { delete(line, "content") }))},
		{name: "review lines element null", context: firstAgentAttachmentContext(withReviewContext(func(contextValue map[string]any) { contextValue["lines"] = []any{nil} }))},
		{name: "review lines bogus type", context: firstAgentAttachmentContext(withReviewLine(func(line map[string]any) { line["type"] = "changed" }))},
		{name: "review lines content null", context: firstAgentAttachmentContext(withReviewLine(func(line map[string]any) { line["content"] = nil }))},
		{name: "review lines missing oldLineNumber", context: firstAgentAttachmentContext(withReviewLine(func(line map[string]any) { delete(line, "oldLineNumber") }))},
	}
}

func TestFirstAgentContextRejectsInvalidAttachmentsBeforeCreatingResources(t *testing.T) {
	operations := []struct {
		operation string
		tag       string
	}{
		{operation: firstAgentCreateWorktreeOp, tag: "worktree"},
		{operation: firstAgentWorkspaceCreateOp, tag: "workspace"},
	}
	for _, op := range operations {
		t.Run(op.tag, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			generator := &fakeNamingGenerator{fn: func(context.Context, string) (naming.Result, error) {
				return naming.Result{Branch: "unexpected/branch"}, nil
			}}
			srv.namingGenerator = generator
			repo := t.TempDir()
			gitInit(t, repo)
			ctx, wsURL := directHelloGate(t, srv)
			ws := dialOpenSession(t, ctx, wsURL, "invalid-first-agent-"+op.tag)

			for index, tc := range invalidFirstAgentCases() {
				t.Run(tc.name, func(t *testing.T) {
					requestID := fmt.Sprintf("invalid_%s_%d", op.tag, index)
					slug := fmt.Sprintf("invalid-%s-%d", op.tag, index)
					payload := sendFirstAgentRequest(t, ctx, ws, op.operation,
						firstAgentRequestFor(op.operation, repo, slug, requestID, tc.context))
					if payload["requestId"] != requestID {
						t.Fatalf("requestId = %v, want %q", payload["requestId"], requestID)
					}
					if payload["errorCode"] != "invalid_request" || payload["error"] != "Invalid firstAgentContext" {
						t.Fatalf("expected invalid firstAgentContext, got %+v", payload)
					}
					if payload["workspace"] != nil {
						t.Fatalf("workspace = %+v, want nil", payload["workspace"])
					}
					if errorText, _ := payload["error"].(string); strings.Contains(errorText, firstAgentPromptCanary) || strings.Contains(errorText, "TOP-SECRET") {
						t.Fatalf("error leaked the prompt: %q", errorText)
					}
				})
			}

			srv.autoNameWg.Wait()
			if calls := generator.callCount(); calls != 0 {
				t.Fatalf("naming generator calls = %d, want 0 for rejected requests", calls)
			}
			projects, err := srv.store.ListProjects()
			if err != nil {
				t.Fatal(err)
			}
			if len(projects) != 0 {
				t.Fatalf("projects = %+v, want none created for rejected requests", projects)
			}
			workspaces, err := srv.store.ListWorkspaces()
			if err != nil {
				t.Fatal(err)
			}
			if len(workspaces) != 0 {
				t.Fatalf("workspaces = %+v, want none created for rejected requests", workspaces)
			}
			if _, err := os.Stat(filepath.Join(srv.homeDir, "worktrees")); !os.IsNotExist(err) {
				t.Fatalf("worktrees directory exists after rejected requests: err=%v", err)
			}
		})
	}
}

func TestFirstAgentContextRejectsUnsafeJSONIntegerBeforeCreatingResources(t *testing.T) {
	operations := []struct {
		operation string
		tag       string
	}{
		{operation: firstAgentCreateWorktreeOp, tag: "worktree"},
		{operation: firstAgentWorkspaceCreateOp, tag: "workspace"},
	}
	for _, op := range operations {
		t.Run(op.tag, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			generator := &fakeNamingGenerator{fn: func(context.Context, string) (naming.Result, error) {
				return naming.Result{Branch: "unsafe/number"}, nil
			}}
			srv.namingGenerator = generator
			repo := t.TempDir()
			gitInit(t, repo)
			ctx, wsURL := directHelloGate(t, srv)
			ws := dialOpenSession(t, ctx, wsURL, "unsafe-integer-"+op.tag)
			payload := sendFirstAgentRequest(t, ctx, ws, op.operation,
				firstAgentRequestFor(op.operation, repo, "unsafe-integer-"+op.tag, "unsafe_integer", firstAgentAttachmentContext(
					mutateAttachment(validForgeChangeRequestFixture, setAttachmentField("number", float64(1<<53))),
				)))
			if payload["requestId"] != "unsafe_integer" || payload["errorCode"] != "invalid_request" ||
				payload["error"] != "Invalid firstAgentContext" || payload["workspace"] != nil {
				t.Fatalf("unsafe attachment number was not rejected before creation: %+v", payload)
			}
			srv.autoNameWg.Wait()
			if calls := generator.callCount(); calls != 0 {
				t.Fatalf("naming generator calls = %d, want 0", calls)
			}
			if projects, err := srv.store.ListProjects(); err != nil || len(projects) != 0 {
				t.Fatalf("projects after rejection = %+v, err=%v", projects, err)
			}
			if workspaces, err := srv.store.ListWorkspaces(); err != nil || len(workspaces) != 0 {
				t.Fatalf("workspaces after rejection = %+v, err=%v", workspaces, err)
			}
			if _, err := os.Stat(filepath.Join(srv.homeDir, "worktrees")); !os.IsNotExist(err) {
				t.Fatalf("worktrees directory exists after rejection: err=%v", err)
			}
		})
	}
}

func TestFirstAgentContextAcceptsAttachmentsOnlyAcrossBothCreateEntrypoints(t *testing.T) {
	operations := []struct {
		operation string
		tag       string
	}{
		{operation: firstAgentCreateWorktreeOp, tag: "worktree"},
		{operation: firstAgentWorkspaceCreateOp, tag: "workspace"},
	}
	for _, op := range operations {
		t.Run(op.tag, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			generator := &fakeNamingGenerator{fn: func(context.Context, string) (naming.Result, error) {
				return naming.Result{Branch: "fix/generated-checkout"}, nil
			}}
			srv.namingGenerator = generator
			repo := t.TempDir()
			gitInit(t, repo)
			ctx, wsURL := directHelloGate(t, srv)
			ws := dialOpenSession(t, ctx, wsURL, "valid-first-agent-attachments-"+op.tag)

			contextValue := map[string]any{
				"attachments": []any{
					map[string]any{
						"type":        "forge_change_request",
						"mimeType":    "application/byspace-forge-change-request",
						"number":      7,
						"title":       "Fix checkout",
						"url":         "https://example.test/pr/7",
						"body":        nil,
						"projectPath": "",
						"baseRefName": nil,
						"headRefName": nil,
						"text":        7,
					},
					map[string]any{
						"type":        "forge_issue",
						"mimeType":    "application/byspace-forge-issue",
						"number":      3,
						"title":       "Issue title",
						"url":         "https://example.test/issue/3",
						"body":        nil,
						"projectPath": "",
						"baseRefName": 7,
					},
					map[string]any{
						"type":        "text",
						"mimeType":    "text/plain",
						"text":        "inspect this",
						"contextKind": "",
						"title":       nil,
						"number":      "not-a-number",
						"externalResource": map[string]any{
							"provider": "linear", "providerLabel": "Linear issue", "resourceType": "issue",
							"id": "issue-1", "identifier": "ENG-1", "title": "Issue", "url": "https://example.test/ENG-1",
						},
					},
					map[string]any{
						"type":        "text",
						"mimeType":    "text/plain",
						"contextKind": "chat_history",
						"text":        "FORK-TRANSCRIPT-EXCLUDED",
					},
					map[string]any{
						"type":     "text",
						"mimeType": "text/plain",
						"text":     "",
					},
					map[string]any{
						"type":     "review",
						"mimeType": "application/byspace-review",
						"cwd":      "/repo",
						"mode":     "uncommitted",
						"baseRef":  nil,
						"number":   "not-a-number",
						"comments": []any{
							map[string]any{
								"filePath":   "a.go",
								"side":       "new",
								"lineNumber": 1,
								"body":       "look",
								"context": map[string]any{
									"hunkHeader": "@@ -1 +1 @@",
									"targetLine": map[string]any{
										"oldLineNumber": nil,
										"newLineNumber": 1,
										"type":          "add",
										"content":       "x",
									},
									"lines": []any{},
								},
							},
						},
					},
					map[string]any{
						"type":     "uploaded_file",
						"id":       "",
						"fileName": "",
						"mimeType": "",
						"size":     0,
						"path":     "",
						"comments": "not-an-array",
					},
				},
			}
			requestID := "valid_attachments_" + op.tag
			payload := sendFirstAgentRequest(t, ctx, ws, op.operation,
				firstAgentRequestFor(op.operation, repo, "valid-attachments-"+op.tag, requestID, contextValue))
			desc, ok := payload["workspace"].(map[string]any)
			if !ok || payload["error"] != nil || payload["requestId"] != requestID || desc["status"] != bucketRunning {
				t.Fatalf("expected workspace awaiting first agent, got %+v", payload)
			}
			srv.autoNameWg.Wait()

			wantSeed := strings.Join([]string{
				"<attachments>",
				"GitHub PR #7: Fix checkout",
				"https://example.test/pr/7",
				"GitHub Issue #3: Issue title",
				"https://example.test/issue/3",
				"inspect this",
				"BySpace review attachment (uncommitted)",
				"CWD: /repo",
				"",
				"Comment 1: a.go:new:1",
				"look",
				"@@ -1 +1 @@",
				"Uploaded file: attachment",
				"Path: ",
				"MIME: ",
				"Size: 0 bytes",
				"</attachments>",
			}, "\n")
			if len(generator.calls) != 1 || generator.calls[0] != wantSeed {
				t.Fatalf("naming calls = %#v, want one call with %q", generator.calls, wantSeed)
			}
			if strings.Contains(generator.calls[0], "FORK-TRANSCRIPT-EXCLUDED") {
				t.Fatalf("chat_history leaked into naming seed: %q", generator.calls[0])
			}

			wsID, _ := desc["id"].(string)
			record := srv.findWorkspaceRecord(wsID)
			if record == nil || record.Branch == nil || *record.Branch != "fix/generated-checkout" {
				t.Fatalf("workspace record = %+v, want generated branch", record)
			}
			if !strings.HasPrefix(record.Cwd, filepath.Join(srv.homeDir, "worktrees")) {
				t.Fatalf("worktree path = %q, want under %q", record.Cwd, filepath.Join(srv.homeDir, "worktrees"))
			}
			if info, err := os.Stat(record.Cwd); err != nil || !info.IsDir() {
				t.Fatalf("worktree directory %q unavailable: info=%v err=%v", record.Cwd, info, err)
			}
			if got := gitTestCmd(t, record.Cwd, "rev-parse", "--abbrev-ref", "HEAD"); got != "fix/generated-checkout" {
				t.Fatalf("git branch = %q, want fix/generated-checkout", got)
			}
		})
	}
}

func TestFirstAgentContextPreservesPromptAndIgnoresLegacyTopLevelAttachments(t *testing.T) {
	operations := []struct {
		operation string
		tag       string
	}{
		{operation: firstAgentCreateWorktreeOp, tag: "worktree"},
		{operation: firstAgentWorkspaceCreateOp, tag: "workspace"},
	}
	for _, op := range operations {
		t.Run(op.tag, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			generator := &fakeNamingGenerator{fn: func(context.Context, string) (naming.Result, error) {
				return naming.Result{Branch: "fix/original-prompt"}, nil
			}}
			srv.namingGenerator = generator
			repo := t.TempDir()
			gitInit(t, repo)
			ctx, wsURL := directHelloGate(t, srv)
			ws := dialOpenSession(t, ctx, wsURL, "valid-first-agent-prompt-"+op.tag)

			withoutContext := map[string]any{
				"type":      op.operation,
				"requestId": "legacy_only_" + op.tag,
				"attachments": []any{
					map[string]any{"type": "text", "mimeType": "text/plain", "text": "LEGACY-ATTACHMENT-ONLY"},
				},
			}
			if op.operation == firstAgentWorkspaceCreateOp {
				withoutContext["source"] = map[string]any{
					"kind": "worktree", "cwd": repo, "worktreeSlug": "legacy-only-" + op.tag, "action": "branch-off",
				}
			} else {
				withoutContext["cwd"] = repo
				withoutContext["worktreeSlug"] = "legacy-only-" + op.tag
				withoutContext["action"] = "branch-off"
			}
			payload := sendFirstAgentRequest(t, ctx, ws, op.operation, withoutContext)
			desc, ok := payload["workspace"].(map[string]any)
			if !ok || payload["error"] != nil || payload["requestId"] != "legacy_only_"+op.tag || desc["status"] != bucketDone {
				t.Fatalf("legacy top-level attachments should not create first-agent context: %+v", payload)
			}
			if calls := generator.callCount(); calls != 0 {
				t.Fatalf("naming calls after legacy-only request = %d, want 0", calls)
			}

			withPrompt := map[string]any{
				"type":      op.operation,
				"requestId": "legacy_ignored_" + op.tag,
				"attachments": []any{
					map[string]any{"type": "text", "mimeType": "text/plain", "text": "LEGACY-ATTACHMENT-IGNORED"},
				},
				"firstAgentContext": map[string]any{
					"prompt": "Keep original prompt",
					"attachments": []any{
						map[string]any{"type": "text", "mimeType": "text/plain", "text": "structured attachment"},
						map[string]any{"type": "text", "mimeType": "text/plain", "contextKind": "chat_history", "text": "FORK-EXCLUDED"},
					},
				},
			}
			if op.operation == firstAgentWorkspaceCreateOp {
				withPrompt["source"] = map[string]any{
					"kind": "worktree", "cwd": repo, "worktreeSlug": "legacy-ignored-" + op.tag, "action": "branch-off",
				}
			} else {
				withPrompt["cwd"] = repo
				withPrompt["worktreeSlug"] = "legacy-ignored-" + op.tag
				withPrompt["action"] = "branch-off"
			}
			payload = sendFirstAgentRequest(t, ctx, ws, op.operation, withPrompt)
			desc, ok = payload["workspace"].(map[string]any)
			if !ok || payload["error"] != nil || payload["requestId"] != "legacy_ignored_"+op.tag || desc["status"] != bucketRunning {
				t.Fatalf("expected workspace awaiting first agent, got %+v", payload)
			}
			srv.autoNameWg.Wait()
			wantSeed := "<user-prompt>\nKeep original prompt\n</user-prompt>\n\n<attachments>\nstructured attachment\n</attachments>"
			if len(generator.calls) != 1 || generator.calls[0] != wantSeed {
				t.Fatalf("naming calls = %#v, want one call with %q", generator.calls, wantSeed)
			}
			wsID, _ := desc["id"].(string)
			record := srv.findWorkspaceRecord(wsID)
			if record == nil || record.Branch == nil || *record.Branch != "fix/original-prompt" {
				t.Fatalf("workspace record = %+v, want generated branch", record)
			}
			if info, err := os.Stat(record.Cwd); err != nil || !info.IsDir() {
				t.Fatalf("worktree directory %q unavailable: info=%v err=%v", record.Cwd, info, err)
			}
		})
	}
}

func TestPromptAttachmentPolicySharedByParseAndRender(t *testing.T) {
	first, err := parseWorkspaceFirstAgent(mapToRawJSON(t, map[string]any{
		"attachments": []any{
			map[string]any{
				"type":     "forge_change_request",
				"mimeType": "application/byspace-forge-change-request",
				"number":   7,
				"title":    "Fix checkout",
				"url":      "https://example.test/pr/7",
			},
			map[string]any{
				"type":     "forge_issue",
				"mimeType": "application/byspace-forge-issue",
				"number":   3,
				"title":    "Issue title",
				"url":      "https://example.test/issue/3",
			},
		},
	}))
	if err != nil || first == nil || len(first.Attachments) != 2 {
		t.Fatalf("parseWorkspaceFirstAgent = %+v, err=%v", first, err)
	}
	if first.Attachments[0].Forge != "github" || first.Attachments[1].Forge != "github" {
		t.Fatalf("default forge = %q/%q, want github/github", first.Attachments[0].Forge, first.Attachments[1].Forge)
	}
	for _, numericToken := range []struct {
		raw  string
		want int
	}{{raw: "1.0", want: 1}, {raw: "1e2", want: 100}} {
		raw := []byte(`{"attachments":[{"type":"forge_change_request","mimeType":"application/byspace-forge-change-request","number":` + numericToken.raw + `,"title":"number","url":"https://example.test/change/number"}]}`)
		firstWithEquivalentNumber, parseErr := parseWorkspaceFirstAgent(raw)
		if parseErr != nil || firstWithEquivalentNumber == nil || len(firstWithEquivalentNumber.Attachments) != 1 ||
			firstWithEquivalentNumber.Attachments[0].Number != numericToken.want {
			t.Fatalf("JSON number %s parsed as %+v, err=%v; want %d", numericToken.raw, firstWithEquivalentNumber, parseErr, numericToken.want)
		}
	}

	if got := renderAttachment(promptAttachment{Type: "forge_change_request", Number: 7, Title: "Fix checkout", URL: "https://example.test/pr/7"}, "fallback"); got != "GitHub PR #7: Fix checkout\nhttps://example.test/pr/7" {
		t.Fatalf("rendered change request = %q", got)
	}
	if got := renderAttachment(promptAttachment{Type: "forge_issue", Number: 3, Title: "Issue title", URL: "https://example.test/issue/3"}, "fallback"); got != "GitHub Issue #3: Issue title\nhttps://example.test/issue/3" {
		t.Fatalf("rendered issue = %q", got)
	}
	if got := renderAttachment(promptAttachment{Type: "forge_change_request", Forge: "gitlab", Number: 4, Title: "MR title", URL: "u"}, "fallback"); !strings.Contains(got, "GitLab MR !4: MR title") {
		t.Fatalf("explicit forge rendered = %q", got)
	}

	emptyFirst, err := parseWorkspaceFirstAgent(mapToRawJSON(t, map[string]any{
		"prompt": "",
		"extra":  7,
		"attachments": []any{
			map[string]any{
				"type": "forge_change_request", "mimeType": "application/byspace-forge-change-request",
				"forge": "", "number": 1, "title": "", "url": "", "body": nil,
				"projectPath": "", "baseRefName": nil, "headRefName": nil, "extra": 7,
			},
			map[string]any{
				"type": "forge_issue", "mimeType": "application/byspace-forge-issue",
				"forge": "", "number": 1, "title": "", "url": "", "body": nil,
				"projectPath": "", "baseRefName": 7,
			},
			map[string]any{
				"type": "text", "mimeType": "text/plain", "contextKind": "", "title": nil, "text": "",
				"externalResource": map[string]any{
					"provider": "", "providerLabel": "", "resourceType": "", "id": "",
					"identifier": "", "title": "", "url": "", "extra": 7,
				},
				"number": "ignored",
			},
			map[string]any{
				"type": "review", "mimeType": "application/byspace-review", "cwd": "", "mode": "base",
				"baseRef": nil,
				"comments": []any{map[string]any{
					"filePath": "", "side": "old", "lineNumber": 1, "body": "",
					"context": map[string]any{
						"hunkHeader": "",
						"targetLine": map[string]any{
							"oldLineNumber": 1, "newLineNumber": nil, "type": "context", "content": "",
						},
						"lines": []any{},
					},
				}},
				"number": "ignored",
			},
			map[string]any{
				"type": "uploaded_file", "id": "", "fileName": "", "mimeType": "", "size": 0, "path": "",
				"comments": "ignored",
			},
		},
	}))
	if err != nil || emptyFirst == nil || len(emptyFirst.Attachments) != 5 {
		t.Fatalf("empty-value firstAgentContext = %+v, err=%v", emptyFirst, err)
	}
	if emptyFirst.Attachments[0].Forge != "" || emptyFirst.Attachments[1].Forge != "" {
		t.Fatalf("explicit empty forge = %q/%q, want canonical schema empty strings", emptyFirst.Attachments[0].Forge, emptyFirst.Attachments[1].Forge)
	}
	// The generated contract applies the schema default only when forge is omitted; rendering
	// still uses the shared GitHub fallback for an explicitly empty forge.
	omittedForge, err := parseWorkspaceFirstAgent(mapToRawJSON(t, map[string]any{
		"attachments": []any{
			map[string]any{
				"type": "forge_change_request", "mimeType": "application/byspace-forge-change-request",
				"number": 1, "title": "", "url": "",
			},
		},
	}))
	if err != nil || omittedForge == nil || len(omittedForge.Attachments) != 1 || omittedForge.Attachments[0].Forge != "github" {
		t.Fatalf("omitted forge = %+v, err=%v; want github", omittedForge, err)
	}
	if got := renderAttachment(emptyFirst.Attachments[0], "fallback"); !strings.Contains(got, "GitHub PR #1") {
		t.Fatalf("empty forge render = %q, want GitHub fallback", got)
	}
}

func mapToRawJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
