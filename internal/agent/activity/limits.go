package activity

import (
	"encoding/json"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// Limits on what a timeline item may carry.
//
// Ported from agent-timeline-content.ts. A tool call's output is whatever the command printed — a
// build log, a minified bundle, a `cat` of a large file — and it travels to every connected client
// on every timeline fetch. Without a cap, one `cat` of a 5 MB file multiplies by client count.
const (
	// ToolCallContentMaxLength bounds shell output, plain text, and failed-shell error content.
	ToolCallContentMaxLength = sdk.ToolCallContentMaxLength
	// PluginTimelineDataMaxBytes bounds a plugin's free-form data payload.
	PluginTimelineDataMaxBytes = 64 * 1024
)

// LimitTimelineDetails drops a details payload that is too large.
//
// Dropped rather than truncated: the field is free-form JSON whose structure the daemon does not
// know, so a byte-level truncation would produce invalid JSON. Dropping the whole field is the
// honest outcome — the item still carries its name and status.
func LimitTimelineDetails(details any) any {
	if details == nil {
		return nil
	}
	encoded, err := json.Marshal(details)
	if err != nil {
		return details
	}
	if len(encoded) > PluginTimelineDataMaxBytes {
		return nil
	}
	return details
}

// AssertPluginTimelineDataSize reports an oversized plugin payload.
func AssertPluginTimelineDataSize(data any) error {
	encoded, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if len(encoded) > PluginTimelineDataMaxBytes {
		return errPluginDataTooLarge
	}
	return nil
}

// errPluginDataTooLarge is returned by AssertPluginTimelineDataSize.
var errPluginDataTooLarge = &oversizedError{}

type oversizedError struct{}

func (*oversizedError) Error() string {
	return "plugin timeline item data exceeds the size limit"
}

// LimitTimelineItemContent applies the shared projection to a map-shaped tool call.
func LimitTimelineItemContent(item map[string]any) map[string]any {
	if item["type"] != "tool_call" {
		return item
	}
	detail, ok := item["detail"].(map[string]any)
	if !ok {
		return item
	}
	status, _ := item["status"].(string)
	limited := sdk.LimitTimelineItemContent(sdk.TimelineItem{
		Type: "tool_call", Status: status, Detail: detail, Error: item["error"],
	})
	item["detail"] = limited.Detail
	if _, exists := item["error"]; exists {
		item["error"] = limited.Error
	}
	return item
}
