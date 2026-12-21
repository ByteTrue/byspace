package providers

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type museReadRPC struct {
	calls     []map[string]any
	responses []string
	callCh    chan struct{}
}

func (r *museReadRPC) Request(_ context.Context, method string, params any) (json.RawMessage, error) {
	if method != "session/read" {
		return json.RawMessage(`{}`), nil
	}
	p, _ := params.(map[string]any)
	r.calls = append(r.calls, p)
	if r.callCh != nil {
		select {
		case r.callCh <- struct{}{}:
		default:
		}
	}
	i := len(r.calls) - 1
	if i >= len(r.responses) {
		i = len(r.responses) - 1
	}
	return json.RawMessage(r.responses[i]), nil
}
func (*museReadRPC) Close() error { return nil }

func TestMuseCursorReadPagesAndFoldsNativeHistory(t *testing.T) {
	rpc := &museReadRPC{responses: []string{
		`{"items":[{"itemId":"a","revision":1,"kind":"agentMessage","text":"one"}],"nextCursor":"c2","hasMore":true}`,
		`{"items":[{"itemId":"b","revision":1,"kind":"agentMessage","text":"two"}],"hasMore":false}`,
	}}
	s := &MuseSession{conn: rpc, id: "parent", viewCursor: "c1", timeline: []sdk.TimelineEntry{}, subs: map[int]func(map[string]any){}}
	s.recoverMuseHistory(context.Background())
	rows := s.Timeline()
	if len(rpc.calls) != 2 || len(rows) != 2 || rows[0].Item.MessageID != "a" || rows[1].Item.MessageID != "b" || s.viewCursor != "c2" {
		t.Fatalf("calls=%v cursor=%q rows=%+v", rpc.calls, s.viewCursor, rows)
	}
}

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

func TestMuseSilentResumeRecoversHistory(t *testing.T) {
	rpc := &museReadRPC{responses: []string{`{"items":[{"itemId":"silent","revision":1,"kind":"agentMessage","text":"missed"}]}`}, callCh: make(chan struct{}, 1)}
	s := &MuseSession{conn: rpc, id: "parent", timeline: []sdk.TimelineEntry{}, subs: map[int]func(map[string]any){}, finish: closedSignal()}
	s.recoverMuseHistoryAfterSilence()
	select {
	case <-rpc.callCh:
	case <-time.After(2 * time.Second):
		t.Fatal("silent resume did not request native history")
	}
	if rows := s.Timeline(); len(rows) != 1 || rows[0].Item.Text != "missed" {
		t.Fatalf("rows=%+v", rows)
	}
}
