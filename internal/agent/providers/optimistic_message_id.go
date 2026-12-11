package providers

import (
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// takeOptimisticMessageID consumes the id SetNextOptimisticMessageID recorded, so a later turn cannot
// inherit it. Providers call it under their own lock.
func takeOptimisticMessageID(id *string) string {
	trimmed := strings.TrimSpace(*id)
	*id = ""
	return trimmed
}

// userMessage builds the row for a prompt, stamping the optimistic identity when there is one.
//
// The id has to come back on the provider's own row: the app renders the bubble optimistically
// from it, then reconciles — or drops its copy — when the row arrives. A row without it is a
// second bubble and a submission that never settles. MessageID mirrors it because the app keys
// the rewind trigger on `capabilities && messageId`, and a user row the provider took ownership of
// needs something to rewind to.
func userMessage(text string, optimisticID string) sdk.TimelineItem {
	item := sdk.TimelineItem{Type: "user_message", Text: text}
	if optimisticID != "" {
		item.MessageID = optimisticID
		item.OptimisticMessageID = optimisticID
	}
	return item
}
