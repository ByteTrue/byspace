package providers

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type museReadRPC struct {
	calls     []map[string]any
	responses []string
}

func (r *museReadRPC) Request(_ context.Context, method string, params any) (json.RawMessage, error) {
	if method != "session/read" {
		return json.RawMessage(`{}`), nil
	}
	p, _ := params.(map[string]any)
	r.calls = append(r.calls, p)
	i := len(r.calls) - 1
	if i >= len(r.responses) {
		i = len(r.responses) - 1
	}
	return json.RawMessage(r.responses[i]), nil
}
func (*museReadRPC) Close() error { return nil }

func TestMuseChildTimelineFinalReadRecoversOutputAndStatus(t *testing.T) {
	rpc := &museReadRPC{responses: []string{`{"session":{"status":"completed"},"items":[{"itemId":"child-answer","revision":2,"kind":"agentMessage","text":"child final"}]}`}}
	s := &MuseSession{conn: rpc, id: "parent", childSessions: map[string]sdk.SubagentDescriptor{"child": {ID: "child", SessionID: "child", Status: "running"}}, childTimelines: map[string][]sdk.TimelineEntry{}}
	rows, err := s.SubagentTimeline("parent-agent", "child")
	if err != nil || len(rows) != 1 || rows[0].Item.Text != "child final" {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	child, ok := s.GetSubagent("parent-agent", "child")
	if !ok || child.Status != "completed" {
		t.Fatalf("child=%+v ok=%v", child, ok)
	}
}
