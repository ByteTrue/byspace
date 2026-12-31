// Package ghostty embeds the same pinned VT engine as the original host.
// See VERSION for the upstream archive and ../ghostty-vt.LICENSE for its license.
package ghostty

import _ "embed"

//go:embed ghostty-vt.wasm
var Binary []byte
