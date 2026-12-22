package server

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestProviderSwitchContextBoundsMetadata(t *testing.T) {
	rows := []sdk.TimelineEntry{{Item: sdk.TimelineItem{Type: "user_message", Text: "last user request"}}}
	context := buildSwitchContext(rows, strings.Repeat("世", 30000), strings.Repeat("界", 30000))
	if len(context) > switchContextBudget || !utf8.ValidString(context) || !strings.Contains(context, "last user request") {
		t.Fatalf("invalid bounded context: bytes=%d valid=%v", len(context), utf8.ValidString(context))
	}
}
