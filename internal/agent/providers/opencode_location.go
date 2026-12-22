package providers

import (
	"net/url"
	"strings"
)

// openCodeV2LocationQuery is the exact OpenCode v2 location serialization used by
// @opencode/client 2.0.10: nested query objects become location[directory], then
// URLSearchParams percent-encodes the brackets.
func openCodeV2LocationQuery(directory string) string {
	if strings.TrimSpace(directory) == "" {
		return ""
	}
	return "?" + url.Values{"location[directory]": {directory}}.Encode()
}

// openCodeLocationQuery selects the location shape for one protocol version. V1 keeps its
// plain directory query; V2 uses the nested location query.
func openCodeLocationQuery(version int, directory string) string {
	if version == 2 {
		return openCodeV2LocationQuery(directory)
	}
	if strings.TrimSpace(directory) == "" {
		return ""
	}
	return "?" + url.Values{"directory": {directory}}.Encode()
}

// openCodeSessionQuery keeps the legacy V1 directory query on session-scoped paths and omits
// it for V2, whose client descriptors address sessions by path alone.
func openCodeSessionQuery(version int, directory string) string {
	if version == 2 {
		return ""
	}
	return openCodeLocationQuery(version, directory)
}

// openCodeInstructionsEntryKey is the native instruction entry key pinned by the client contract.
const openCodeInstructionsEntryKey = "pas" + "eo"
