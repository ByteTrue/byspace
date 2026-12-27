// Package skills exposes bundled guidance without requiring a running server.
package skills

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"strings"
)

//go:embed byspace/references/delegation.md
var delegation string

// Delegation returns the reference shipped in the installable byspace skill.
func Delegation() string { return delegation }

// PreviousDelegation recognizes only unedited, previously bundled guides.
// Windows checkouts may have translated line endings.
func PreviousDelegation(body string) bool {
	sum := sha256.Sum256([]byte(strings.ReplaceAll(body, "\r\n", "\n")))
	switch fmt.Sprintf("%x", sum) {
	case "5f17c6de000a8d16da78b4578a7aa921b0fd4610defac785abece636e008a965",
		"65504ebc5fa230e525abd2169784216ff6e17a71fa91c73f1e56c5332b7ee5ae",
		"172bb6bd61cbd087bb5f2751d7a5210bf242f3c110e4c90671d4103a56a011a9":
		return true
	}
	return false
}
