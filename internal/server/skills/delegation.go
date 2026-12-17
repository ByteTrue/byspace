// Package skills exposes bundled guidance without requiring a running server.
package skills

import _ "embed"

//go:embed byspace/references/delegation.md
var delegation string

// Delegation returns the reference shipped in the installable byspace skill.
func Delegation() string { return delegation }
