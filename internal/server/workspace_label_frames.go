package server

import (
	"context"

	"github.com/ByteTrue/byspace/internal/store"
)

// Queued and direct replies share one wire definition. Frames retain only the
// values they publish, not all workspaces touched by a rename or deletion.
type workspaceLabelFrame interface {
	sendLabelFrame(context.Context, *Server, frameSink) error
}

type labelListFrame struct {
	requestID  string
	labels     []store.LabelDefinition
	mode       string
	generation string
	headSeq    int
	removals   []map[string]any
}

func (list labelListFrame) sendLabelFrame(ctx context.Context, s *Server, sink frameSink) error {
	return s.sendSessionMsg(ctx, sink, "workspace.label.list.response", map[string]any{
		"requestId": list.requestID,
		"labels":    list.labels,
		"sync": map[string]any{
			"mode":       list.mode,
			"generation": list.generation,
			"headSeq":    list.headSeq,
			"removals":   list.removals,
		},
	})
}

type labelAssignmentFrame struct {
	requestID       string
	label           store.LabelDefinition
	workspaceLabels []string
}

func (result labelAssignmentFrame) sendLabelFrame(ctx context.Context, s *Server, sink frameSink) error {
	return s.sendSessionMsg(ctx, sink, "workspace.label.assignment.set.response", map[string]any{
		"requestId":       result.requestID,
		"label":           result.label,
		"workspaceLabels": result.workspaceLabels,
	})
}

type labelUpdateFrame struct {
	requestID string
	label     store.LabelDefinition
	affected  int
}

func (result labelUpdateFrame) sendLabelFrame(ctx context.Context, s *Server, sink frameSink) error {
	return s.sendSessionMsg(ctx, sink, "workspace.label.update.response", map[string]any{
		"requestId":              result.requestID,
		"label":                  result.label,
		"affectedWorkspaceCount": result.affected,
	})
}

type labelDeleteFrame struct {
	requestID string
	affected  int
}

func (result labelDeleteFrame) sendLabelFrame(ctx context.Context, s *Server, sink frameSink) error {
	return s.sendSessionMsg(ctx, sink, "workspace.label.delete.response", map[string]any{
		"requestId":              result.requestID,
		"affectedWorkspaceCount": result.affected,
	})
}

type labelInspectFrame struct {
	requestID string
	affected  int
}

func (result labelInspectFrame) sendLabelFrame(ctx context.Context, s *Server, sink frameSink) error {
	return s.sendSessionMsg(ctx, sink, "workspace.label.delete.inspect.response", map[string]any{
		"requestId":              result.requestID,
		"affectedWorkspaceCount": result.affected,
	})
}

type labelErrorFrame struct {
	requestID   string
	requestType string
	code        string
	message     string
}

func (failure labelErrorFrame) sendLabelFrame(ctx context.Context, s *Server, sink frameSink) error {
	return s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
		"requestId":   failure.requestID,
		"requestType": failure.requestType,
		"code":        failure.code,
		"error":       failure.message,
	})
}

func (entry workspaceLabelJournalEntry) sendLabelFrame(ctx context.Context, s *Server, sink frameSink) error {
	change := entry.change
	update := map[string]any{"kind": change.kind, "generation": entry.generation, "seq": entry.seq}
	if change.kind == "remove" {
		update["name"] = change.name
	} else {
		update["label"] = change.label
		if change.previousName != "" {
			update["previousName"] = change.previousName
		}
	}
	return s.sendSessionMsg(ctx, sink, "workspace.label.update", update)
}
