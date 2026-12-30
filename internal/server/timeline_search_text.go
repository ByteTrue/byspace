package server

import (
	"context"
	"encoding/json"
)

const timelineSearchTextPageRows = 80
const timelineSearchTextPageBytes = 512 << 10

type timelineSearchTextRow struct {
	Seq  int    `json:"seq"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// The browser uses its Markdown parser to count what can actually be highlighted.
// Keep these reads separate from the displayed timeline so scanning has no scroll,
// subscription, or replica effects.
func (s *Server) handleTimelineSearchText(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		AgentID   string `json:"agentId"`
		Cursor    *struct {
			Epoch   string `json:"epoch"`
			NextSeq int    `json:"nextSeq"`
			EndSeq  int    `json:"endSeq"`
			Offset  int    `json:"offset"`
		} `json:"cursor"`
	}
	if json.Unmarshal(raw, &req) != nil {
		return
	}
	rows := []timelineSearchTextRow{}
	reply := map[string]any{
		"requestId": req.RequestID, "agentId": req.AgentID, "epoch": s.epoch,
		"rows": rows, "nextCursor": nil, "error": nil,
	}
	send := func() {
		_ = s.sendSessionMsg(ctx, sink, "agent.timeline.search_text.list.response", reply)
	}

	read, err := s.queries().agentHistoryForRead(req.AgentID)
	if err != nil || !read.readable || read.record.ArchivedAt != nil || read.record.Internal {
		reply["error"] = "Conversation history is unavailable"
		send()
		return
	}
	endSeq := 0
	for _, row := range read.rows {
		endSeq = max(endSeq, timelineSeqEndOf(row))
	}
	offset := 0
	if req.Cursor != nil {
		if req.Cursor.Epoch != s.epoch || req.Cursor.NextSeq != read.nextSeq || req.Cursor.EndSeq != endSeq || req.Cursor.Offset < 0 {
			reply["error"] = "Conversation changed during search"
			send()
			return
		}
		offset = req.Cursor.Offset
	}

	bytes := 0
	projected := projectTimelineRows(read.rows, "projected")
	for index := offset; index < len(projected); index++ {
		if ctx.Err() != nil {
			return
		}
		item, visible := visibleUserTimelineItem(projected[index].Item)
		if !visible {
			continue
		}
		switch item.Type {
		case "user_message", "assistant_message", "reasoning":
		default:
			continue
		}
		row := timelineSearchTextRow{Seq: projected[index].SeqEnd, Kind: item.Type, Text: item.Text}
		encoded, err := json.Marshal(row)
		if err != nil || len(encoded) > timelineSearchTextPageBytes {
			reply["error"] = "Conversation entry is too large to search"
			send()
			return
		}
		if len(rows) == timelineSearchTextPageRows || bytes+len(encoded) > timelineSearchTextPageBytes {
			reply["nextCursor"] = map[string]any{
				"epoch": s.epoch, "nextSeq": read.nextSeq, "endSeq": endSeq, "offset": index,
			}
			break
		}
		bytes += len(encoded)
		rows = append(rows, row)
	}
	reply["rows"] = rows
	send()
}
