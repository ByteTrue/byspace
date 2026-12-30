// Package ghostty embeds the same pinned VT engine as the original host.
// See ../VERSION and ../internal/abi.ts. No runtime downloads or file lookup.
package ghostty

import _ "embed"

//go:embed ghostty-vt.wasm
var Binary []byte
