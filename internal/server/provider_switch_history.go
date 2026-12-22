package server

import (
	"maps"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// Native identifiers belong to a session, not to the BySpace chat. Once a
// segment is retired, namespace them so a target using call-1/turn-1 cannot
// update or collapse the source's rows. Optimistic user IDs are already global.
func freezeProviderSegment(input []sdk.TimelineEntry) []sdk.TimelineEntry {
	prefix := "byspace-history:" + newMessageID() + ":"
	name := func(id string) string {
		if id == "" || strings.HasPrefix(id, "byspace-history:") {
			return id
		}
		return prefix + id
	}
	rows := append([]sdk.TimelineEntry(nil), input...)
	for i := range rows {
		rows[i].TurnID = name(rows[i].TurnID)
		rows[i].Item.MessageID = name(rows[i].Item.MessageID)
		rows[i].Item.CallID = name(rows[i].Item.CallID)
		if parent, ok := rows[i].Item.Metadata["parentToolCallId"].(string); ok {
			rows[i].Item.Metadata = maps.Clone(rows[i].Item.Metadata)
			rows[i].Item.Metadata["parentToolCallId"] = name(parent)
		}
	}
	return rows
}
