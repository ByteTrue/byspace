package providers

import "github.com/ByteTrue/byspace/internal/agent/sdk"

// FX uses model-facing argument names rather than the edit row's canonical names.
// Reapply on every snapshot: an update may replace rawInput after the initial call.
func decorateFXTool(item *sdk.TimelineItem) {
	input, ok := item.Metadata["rawInput"].(map[string]any)
	if !ok {
		return
	}
	path, ok := input["path"].(string)
	if !ok {
		return
	}
	// ACP titles can be summaries ("Writing"), not native tool names. For file-edit
	// calls the native argument shape identifies FX's operation without parsing titles.
	_, hasContent := input["content"]
	_, hasOld := input["old_string"]
	_, hasNew := input["new_string"]
	switch {
	case item.Name == "edit_file" || item.Metadata["kind"] == "edit" && (hasOld || hasNew):
		item.Metadata["rawInput"] = map[string]any{"filePath": path, "oldString": input["old_string"], "newString": input["new_string"]}
	case item.Name == "write_file" || item.Metadata["kind"] == "edit" && hasContent:
		item.Metadata["rawInput"] = map[string]any{"filePath": path, "newString": input["content"]}
	}
}
