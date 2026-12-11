package providers

import (
	"os"
	"strings"
	"testing"
)

func TestTakeOptimisticMessageIDConsumesOnce(t *testing.T) {
	var id string
	if got := takeOptimisticMessageID(&id); got != "" {
		t.Fatalf("empty id: got %q", got)
	}
	id = "  client-1  "
	if got := takeOptimisticMessageID(&id); got != "client-1" {
		t.Fatalf("trimmed id: got %q", got)
	}
	if got := takeOptimisticMessageID(&id); got != "" {
		t.Fatalf("second take must be empty, got %q", got)
	}
}

func TestUserMessageStampsTheOptimisticIdentity(t *testing.T) {
	item := userMessage("hi", "client-1")
	if item.Type != "user_message" || item.Text != "hi" {
		t.Fatalf("wrong row: %+v", item)
	}
	if item.OptimisticMessageID != "client-1" || item.MessageID != "client-1" {
		t.Fatalf("optimistic identity not stamped: %+v", item)
	}

	// Without an optimistic identity the row must not invent one: the app would then match a row
	// that was never submitted.
	plain := userMessage("hi", "")
	if plain.OptimisticMessageID != "" || plain.MessageID != "" {
		t.Fatalf("invented id: %+v", plain)
	}
}

// Every provider has to stamp the optimistic identity on the user row it appends, or the app keeps
// its optimistic bubble and never settles the submission. Mock and pi build that row themselves and
// are covered by their own tests; the rest go through the helper, which this guards.
func TestEveryProviderStampsTheOptimisticIdentity(t *testing.T) {
	for _, file := range []string{"claude.go", "codex.go", "opencode.go", "acp.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		if !strings.Contains(string(src), "userMessage(message, optimisticMsgID)") {
			t.Errorf("%s never calls userMessage, so its user row carries no optimistic identity", file)
		}
	}
}
