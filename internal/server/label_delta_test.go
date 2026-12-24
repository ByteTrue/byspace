package server

import (
	"context"
	"strings"
	"testing"
	"time"
)

type testLabelReplica struct {
	labels     map[string]string
	generation string
	afterSeq   int
}

func newTestLabelReplica() *testLabelReplica {
	return &testLabelReplica{labels: map[string]string{}}
}

func testLabelKey(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}

func (r *testLabelReplica) applyList(t *testing.T, payload map[string]any) {
	t.Helper()
	labels, sync := labelListSyncPayload(t, payload)
	mode, _ := sync["mode"].(string)
	if mode == "snapshot" {
		r.labels = map[string]string{}
	}
	if removals, ok := sync["removals"].([]any); ok {
		for _, raw := range removals {
			removal, ok := raw.(map[string]any)
			if !ok {
				t.Fatalf("removal = %#v", raw)
			}
			name, _ := removal["name"].(string)
			delete(r.labels, testLabelKey(name))
		}
	}
	for _, label := range labels {
		name, _ := label["name"].(string)
		color, _ := label["color"].(string)
		r.labels[testLabelKey(name)] = name + "\x00" + color
	}
	generation, _ := sync["generation"].(string)
	headSeq, _ := sync["headSeq"].(float64)
	r.generation = generation
	r.afterSeq = int(headSeq)
}

func labelSnapshotRequest(requestID string) map[string]any {
	return map[string]any{"type": "workspace.label.list.request", "requestId": requestID}
}

func TestLabelCursorDeltaReplaysToFinalSnapshot(t *testing.T) {
	type step struct {
		message map[string]any
		want    string
	}
	assign := func(requestID, workspaceID, name, color string) step {
		return step{
			message: map[string]any{
				"type": "workspace.label.assignment.set.request", "requestId": requestID,
				"workspaceId": workspaceID, "assigned": true,
				"label": map[string]any{"name": name, "color": color},
			},
			want: "workspace.label.assignment.set.response",
		}
	}
	update := func(requestID, name, newName, color string) step {
		message := map[string]any{"type": "workspace.label.update.request", "requestId": requestID, "name": name}
		if newName != "" {
			message["newName"] = newName
		}
		if color != "" {
			message["color"] = color
		}
		return step{message: message, want: "workspace.label.update.response"}
	}
	remove := func(requestID, name string) step {
		return step{
			message: map[string]any{"type": "workspace.label.delete.request", "requestId": requestID, "name": name},
			want:    "workspace.label.delete.response",
		}
	}

	for _, tc := range []struct {
		name       string
		setup      []step
		mutations  []step
		wantLabels int
		wantRemove int
		wantName   string
		wantSeq    int
	}{
		{
			name:       "recolor then delete existing label",
			setup:      []step{assign("seed", "", "A", "red")},
			mutations:  []step{update("recolor", "A", "", "sky"), remove("delete", "A")},
			wantLabels: 0,
			wantRemove: 1,
			wantName:   "A",
			wantSeq:    3,
		},
		{
			name:       "case edit then delete existing label",
			setup:      []step{assign("seed", "", "A", "red")},
			mutations:  []step{update("recase", "A", "a", ""), remove("delete", "a")},
			wantLabels: 0,
			wantRemove: 1,
			wantName:   "A",
			wantSeq:    3,
		},
		{
			name:       "recolor then rename existing label",
			setup:      []step{assign("seed", "", "A", "red")},
			mutations:  []step{update("recolor", "A", "", "sky"), update("rename", "A", "B", "")},
			wantLabels: 1,
			wantRemove: 1,
			wantName:   "A",
			wantSeq:    3,
		},
		{
			name:       "case edit then rename existing label",
			setup:      []step{assign("seed", "", "A", "red")},
			mutations:  []step{update("recase", "A", "a", ""), update("rename", "a", "B", "")},
			wantLabels: 1,
			wantRemove: 1,
			wantName:   "A",
			wantSeq:    3,
		},
		{
			name:       "rename away and back then delete",
			setup:      []step{assign("seed", "", "A", "red")},
			mutations:  []step{update("rename-ab", "A", "B", ""), update("rename-ba", "B", "A", ""), remove("delete", "A")},
			wantLabels: 0,
			wantRemove: 1,
			wantName:   "A",
			wantSeq:    4,
		},
		{
			name:       "create recolor delete stays compressed",
			setup:      nil,
			mutations:  []step{assign("create", "", "C", "red"), update("recolor", "C", "", "sky"), remove("delete", "C")},
			wantLabels: 0,
			wantRemove: 0,
		},
		{
			name:       "create rename delete stays compressed",
			setup:      nil,
			mutations:  []step{assign("create", "", "C", "red"), update("rename", "C", "D", ""), remove("delete", "D")},
			wantLabels: 0,
			wantRemove: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newLabelSyncTestServer(t, t.TempDir())
			_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			conn := openLabelSyncClient(t, ctx, srv, "label-delta-"+strings.ReplaceAll(tc.name, " ", "-"))

			for _, item := range tc.setup {
				if w, ok := item.message["workspaceId"]; ok && w == "" {
					item.message["workspaceId"] = workspace.WorkspaceID
				}
				_ = sendLabelRequestAwait(t, ctx, conn, item.message, item.want)
			}
			snapshot := sendLabelRequestAwait(t, ctx, conn, labelSnapshotRequest("snapshot-before"), "workspace.label.list.response")
			replica := newTestLabelReplica()
			replica.applyList(t, snapshot)

			for _, item := range tc.mutations {
				if w, ok := item.message["workspaceId"]; ok && w == "" {
					item.message["workspaceId"] = workspace.WorkspaceID
				}
				_ = sendLabelRequestAwait(t, ctx, conn, item.message, item.want)
			}

			catchUp := sendLabelRequestAwait(t, ctx, conn, labelListRequest("catchup", map[string]any{
				"generation": replica.generation,
				"afterSeq":   replica.afterSeq,
			}), "workspace.label.list.response")
			labels, sync := labelListSyncPayload(t, catchUp)
			if sync["mode"] != "changes" {
				t.Fatalf("catch-up mode = %v, want changes: %+v", sync["mode"], catchUp)
			}
			if len(labels) != tc.wantLabels {
				t.Fatalf("catch-up labels = %+v, want %d", labels, tc.wantLabels)
			}
			removals, _ := sync["removals"].([]any)
			if len(removals) != tc.wantRemove {
				t.Fatalf("catch-up removals = %+v, want %d", sync["removals"], tc.wantRemove)
			}
			if tc.wantRemove > 0 {
				removal, _ := removals[0].(map[string]any)
				if removal["name"] != tc.wantName {
					t.Fatalf("catch-up removal = %+v, want name %s", removal, tc.wantName)
				}
				if removal["seq"] != float64(tc.wantSeq) {
					t.Fatalf("catch-up removal = %+v, want seq %d", removal, tc.wantSeq)
				}
			}
			replica.applyList(t, catchUp)

			finalSnapshot := sendLabelRequestAwait(t, ctx, conn, labelSnapshotRequest("snapshot-after"), "workspace.label.list.response")
			expected := newTestLabelReplica()
			expected.applyList(t, finalSnapshot)
			if len(replica.labels) != len(expected.labels) {
				t.Fatalf("replica labels after replay = %+v, want snapshot %+v", replica.labels, expected.labels)
			}
			for key, value := range expected.labels {
				if replica.labels[key] != value {
					t.Fatalf("replica label %q = %q, want %q (replica=%+v snapshot=%+v)", key, replica.labels[key], value, replica.labels, expected.labels)
				}
			}
			if replica.generation != expected.generation || replica.afterSeq != expected.afterSeq {
				t.Fatalf("replica cursor = %s/%d, want %s/%d", replica.generation, replica.afterSeq, expected.generation, expected.afterSeq)
			}
		})
	}
}
