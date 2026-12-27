package server

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

type delayedLabelStore struct {
	workspaceLabelStore
	started     chan struct{}
	release     chan struct{}
	startOnce   sync.Once
	releaseOnce sync.Once
	mu          sync.Mutex
	updates     []string
}

func newDelayedLabelStore(base workspaceLabelStore) *delayedLabelStore {
	return &delayedLabelStore{
		workspaceLabelStore: base,
		started:             make(chan struct{}),
		release:             make(chan struct{}),
	}
}

func (d *delayedLabelStore) LoadLabelCatalog() (store.LabelCatalog, error) {
	d.startOnce.Do(func() { close(d.started) })
	<-d.release
	return d.workspaceLabelStore.LoadLabelCatalog()
}

func (d *delayedLabelStore) UpdateLabel(name string, newName, color *string) (store.LabelUpdateResult, error) {
	d.mu.Lock()
	if color != nil {
		d.updates = append(d.updates, *color)
	}
	d.mu.Unlock()
	return d.workspaceLabelStore.UpdateLabel(name, newName, color)
}

func (d *delayedLabelStore) releaseLoad() {
	d.releaseOnce.Do(func() { close(d.release) })
}

func workspaceLabelPendingOperations(srv *Server) int {
	srv.workspaceLabels.mu.Lock()
	defer srv.workspaceLabels.mu.Unlock()
	return len(srv.workspaceLabels.pending)
}

func labelSinkTexts(sink *recordingSink) []string {
	sink.mu.Lock()
	defer sink.mu.Unlock()
	return append([]string(nil), sink.texts...)
}

func TestSlowLabelCatalogReadKeepsStateAccessibleAndMutationOrder(t *testing.T) {
	srv := newLabelSyncTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Store().SetWorkspaceLabelAssignment(workspace.WorkspaceID, store.LabelDefinition{Name: "A", Color: "red"}, true); err != nil {
		t.Fatal(err)
	}

	subscriber := &recordingSink{}
	writer := &recordingSink{}
	registerLabelTestConnection(srv, subscriber)
	registerLabelTestConnection(srv, writer)
	srv.handleSessionMessage(ctx, subscriber, mustLabelSessionRaw(t, labelListRequest("subscribe", nil)))

	delayed := newDelayedLabelStore(srv.Store())
	srv.workspaceLabels.store = delayed
	defer delayed.releaseLoad()

	listDone := make(chan struct{})
	go func() {
		defer close(listDone)
		srv.handleSessionMessage(ctx, subscriber, mustLabelSessionRaw(t, labelListRequest("slow-list", nil)))
	}()
	select {
	case <-delayed.started:
	case <-ctx.Done():
		t.Fatal("slow catalog read did not start")
	}

	stateReadDone := make(chan struct{})
	go func() {
		defer close(stateReadDone)
		labels := &srv.workspaceLabels
		if labels.hasSink(subscriber) != true {
			t.Error("subscribed sink state disappeared during catalog I/O")
		}
		if srv.hasLabelSubscriber(subscriber) != true {
			t.Error("label subscriber state disappeared during catalog I/O")
		}
		_ = workspaceLabelPendingOperations(srv)
	}()
	select {
	case <-stateReadDone:
	case <-time.After(3 * time.Second):
		t.Fatal("safe label state reads blocked while catalog I/O was in progress")
	}

	recolor := func(requestID, color string) json.RawMessage {
		return mustLabelSessionRaw(t, map[string]any{
			"type": "workspace.label.update.request", "requestId": requestID,
			"name": "A", "color": color,
		})
	}
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		srv.handleSessionMessage(ctx, writer, recolor("recolor-1", "sky"))
	}()
	waitForCondition(t, 3*time.Second, func() bool {
		return workspaceLabelPendingOperations(srv) == 1
	}, "first mutation queued behind the slow read")
	secondDone := make(chan struct{})
	go func() {
		defer close(secondDone)
		srv.handleSessionMessage(ctx, writer, recolor("recolor-2", "emerald"))
	}()
	waitForCondition(t, 3*time.Second, func() bool {
		return workspaceLabelPendingOperations(srv) == 2
	}, "second mutation queued behind the slow read")

	delayed.releaseLoad()
	for _, done := range []<-chan struct{}{listDone, firstDone, secondDone} {
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("label operation did not finish after releasing catalog I/O")
		}
	}

	delayed.mu.Lock()
	updates := append([]string(nil), delayed.updates...)
	delayed.mu.Unlock()
	if !reflect.DeepEqual(updates, []string{"sky", "emerald"}) {
		t.Fatalf("mutation order = %v, want [sky emerald]", updates)
	}
	catalog, err := srv.Store().LoadLabelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if catalog.HeadSeq != 3 || len(catalog.Labels) != 1 || catalog.Labels[0].Color != "emerald" {
		t.Fatalf("catalog = %+v, want headSeq 3 with A emerald", catalog)
	}

	waitForCondition(t, 3*time.Second, func() bool {
		count := 0
		for _, text := range labelSinkTexts(subscriber) {
			if parseLabelWireFrame(t, text).Type == "workspace.label.update" {
				count++
			}
		}
		return count == 2
	}, "two label updates delivered to the subscriber")
	slowListIndex := -1
	updateIndexes := make([]int, 0, 2)
	for index, text := range labelSinkTexts(subscriber) {
		frame := parseLabelWireFrame(t, text)
		if frame.Type == "workspace.label.list.response" && frame.Payload["requestId"] == "slow-list" {
			slowListIndex = index
			labels, _ := frame.Payload["labels"].([]any)
			if len(labels) != 1 {
				t.Fatalf("slow list labels = %+v", frame.Payload["labels"])
			}
			label, _ := labels[0].(map[string]any)
			if label["name"] != "A" || label["color"] != "red" {
				t.Fatalf("slow list label = %+v, want A red", label)
			}
			sync, _ := frame.Payload["sync"].(map[string]any)
			if sync["headSeq"] != float64(1) {
				t.Fatalf("slow list sync = %+v, want headSeq 1", sync)
			}
		}
		if frame.Type == "workspace.label.update" {
			updateIndexes = append(updateIndexes, index)
		}
	}
	if slowListIndex < 0 || len(updateIndexes) != 2 || slowListIndex > updateIndexes[0] {
		t.Fatalf("label frame order slow-list=%d updates=%v, want slow list before both updates", slowListIndex, updateIndexes)
	}
	for offset, index := range updateIndexes {
		frame := parseLabelWireFrame(t, labelSinkTexts(subscriber)[index])
		label, _ := frame.Payload["label"].(map[string]any)
		wantSeq := float64(offset + 2)
		wantColor := []string{"sky", "emerald"}[offset]
		if frame.Payload["seq"] != wantSeq || label["color"] != wantColor {
			t.Fatalf("update %d = %+v, want seq %v color %s", offset, frame.Payload, wantSeq, wantColor)
		}
	}
}
