package protocoldto

import (
	"encoding/json"
	"strings"
	"testing"
)

func decodeNormalizedJSON(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("normalized JSON is invalid: %v (%s)", err, raw)
	}
	return out
}

func TestValidateFirstAgentContextUsesGeneratedContract(t *testing.T) {
	raw := json.RawMessage(`{
		"prompt":"Inspect",
		"extra":"stripped",
		"attachments":[
			{
				"type":"forge_change_request",
				"mimeType":"application/byspace-forge-change-request",
				"number":1.0,
				"title":"Fix checkout",
				"url":"https://example.test/pr/1",
				"text":7,
				"baseRefName":null
			},
			{
				"type":"forge_issue",
				"mimeType":"application/byspace-forge-issue",
				"forge":"",
				"number":3,
				"title":"Issue title",
				"url":"https://example.test/issue/3"
			},
			{
				"type":"text",
				"mimeType":"text/plain",
				"contextKind":"chat_history",
				"text":"Earlier context"
			},
			{
				"type":"review",
				"mimeType":"application/byspace-review",
				"cwd":"/repo",
				"mode":"uncommitted",
				"comments":[{
					"filePath":"a.go",
					"side":"new",
					"lineNumber":1,
					"body":"look",
					"context":{
						"hunkHeader":"@@ -1 +1 @@",
						"targetLine":{"oldLineNumber":null,"newLineNumber":1,"type":"add","content":"x"},
						"lines":[]
					}
				}]
			},
			{
				"type":"uploaded_file",
				"id":"upload_1",
				"fileName":"shot.png",
				"mimeType":"image/png",
				"size":0,
				"path":"/tmp/shot.png"
			}
		]
	}`)
	normalized, err := ValidateProtocolType("FirstAgentContext", raw)
	if err != nil {
		t.Fatalf("valid FirstAgentContext rejected: %v", err)
	}
	if strings.Contains(string(normalized), "extra") || strings.Contains(string(normalized), `"text":7`) {
		t.Fatalf("unknown fields were not stripped by the generated contract: %s", normalized)
	}
	var decoded struct {
		Prompt      string `json:"prompt"`
		Attachments []struct {
			Type   string   `json:"type"`
			Forge  *string  `json:"forge"`
			Number *float64 `json:"number"`
			Size   *int     `json:"size"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(normalized, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Prompt != "Inspect" || len(decoded.Attachments) != 5 {
		t.Fatalf("decoded context = %+v", decoded)
	}
	if decoded.Attachments[0].Forge == nil || *decoded.Attachments[0].Forge != "github" {
		t.Fatalf("omitted forge did not receive the schema default: %+v", decoded.Attachments[0])
	}
	if decoded.Attachments[0].Number == nil || *decoded.Attachments[0].Number != 1 {
		t.Fatalf("1.0 number was not normalized to integer: %+v", decoded.Attachments[0])
	}
	if decoded.Attachments[1].Forge == nil || *decoded.Attachments[1].Forge != "" {
		t.Fatalf("explicit empty forge must preserve canonical schema value: %+v", decoded.Attachments[1])
	}
	if decoded.Attachments[4].Size == nil || *decoded.Attachments[4].Size != 0 {
		t.Fatalf("uploaded size zero was dropped: %+v", decoded.Attachments[4])
	}

	invalid := []struct {
		name string
		raw  string
	}{
		{name: "null", raw: "null"},
		{name: "array", raw: "[]"},
		{name: "prompt wrong type", raw: `{"prompt":7}`},
		{name: "attachments null", raw: `{"attachments":null}`},
		{name: "unknown attachment", raw: `{"attachments":[{"type":"future_attachment"}]}`},
		{
			name: "extra variant field is ignored but missing required is rejected",
			raw:  `{"attachments":[{"type":"text","mimeType":"text/plain","text":7}]}`,
		},
		{
			name: "fractional forge number",
			raw:  `{"attachments":[{"type":"forge_issue","mimeType":"application/byspace-forge-issue","number":1.5,"title":"x","url":"u"}]}`,
		},
		{
			name: "unsafe integer",
			raw:  `{"attachments":[{"type":"uploaded_file","id":"id","fileName":"file","mimeType":"text/plain","size":9007199254740992,"path":"/tmp/file"}]}`,
		},
		{
			name: "bogus review line type",
			raw:  `{"attachments":[{"type":"review","mimeType":"application/byspace-review","cwd":"/repo","mode":"uncommitted","comments":[{"filePath":"a.ts","side":"new","lineNumber":1,"body":"note","context":{"hunkHeader":"@@","targetLine":{"oldLineNumber":null,"newLineNumber":1,"type":"changed","content":"x"},"lines":[]}}]}]}`,
		},
		{
			name: "empty attachment array is valid",
			raw:  `{"attachments":[]}`,
		},
	}
	for _, tc := range invalid {
		_, err := ValidateProtocolType("FirstAgentContext", json.RawMessage(tc.raw))
		wantValid := tc.name == "empty attachment array is valid"
		if wantValid && err != nil {
			t.Fatalf("%s: unexpected rejection: %v", tc.name, err)
		}
		if !wantValid && err == nil {
			t.Fatalf("%s: expected rejection", tc.name)
		}
	}
}

func TestDecodeProtocolMessageNormalizesAndDecodesGeneratedDTO(t *testing.T) {
	raw := json.RawMessage(`{
		"type":"workspace.worktree.create.request",
		"requestId":"req_1",
		"cwd":"/repo",
		"action":"branch-off",
		"futureField":"stripped",
		"firstAgentContext":{
			"attachments":[{
				"type":"forge_change_request",
				"mimeType":"application/byspace-forge-change-request",
				"number":7,
				"title":"Fix checkout",
				"url":"https://example.test/pr/7"
			}]
		}
	}`)
	req, err := DecodeProtocolMessage[CreateBySpaceWorktreeRequest]("workspace.worktree.create.request", raw)
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if req.RequestId != "req_1" || req.Cwd != "/repo" || req.FirstAgentContext == nil {
		t.Fatalf("decoded request = %+v", req)
	}
	if req.FirstAgentContext.Attachments == nil || len(*req.FirstAgentContext.Attachments) != 1 {
		t.Fatalf("decoded attachments = %+v", req.FirstAgentContext.Attachments)
	}
	if normalized, err := ValidateProtocolMessage("workspace.worktree.create.request", raw); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(normalized), "futureField") {
		t.Fatalf("unknown request field was not stripped: %s", normalized)
	}
	if _, err := DecodeProtocolMessage[CreateBySpaceWorktreeRequest](
		"workspace.worktree.create.request",
		json.RawMessage(`{"type":"workspace.worktree.create.request","requestId":"r"}`),
	); err == nil {
		t.Fatal("missing required cwd should fail generated decode")
	}
}

func TestProtocolContractCoversGeneratedDTOs(t *testing.T) {
	contract, err := loadProtocolContract()
	if err != nil {
		t.Fatal(err)
	}
	if len(contract.Messages) != 476 {
		t.Fatalf("contract messages = %d, want 476", len(contract.Messages))
	}
	for message, ref := range contract.Messages {
		name := ref.Ref
		if name == "" {
			name = ref.Name
		}
		if _, ok := contract.Types[name]; !ok {
			t.Fatalf("message %s points to missing type %s", message, name)
		}
	}
}

func TestProtocolRejectsStringForBooleanLiteral(t *testing.T) {
	if _, err := ValidateProtocolMessage("hosts.route.frame.request", json.RawMessage(`{"type":"hosts.route.frame.request","routeId":"r","data":"payload","binary":"false"}`)); err == nil {
		t.Fatal("accepted a string for a boolean literal")
	}
}
