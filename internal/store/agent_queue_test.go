package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/home"
)

func TestAgentQueueCapacityAndIdentity(t *testing.T) {
	dir := t.TempDir()
	st := New(dir)
	if err := st.UpsertAgent(AgentRecord{ID: "recipient", Provider: "mock", Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	author := "author"
	admit := func(ctx context.Context, id, text string) (int64, error) {
		return st.AdmitQueuedPrompt(ctx, "recipient", id, author, []byte(fmt.Sprintf(`{"text":%q}`, text)), []byte(fmt.Sprintf(`{"AccountID":%q}`, author)))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := admit(ctx, "cancelled", "discard"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for i := 1; i <= 100; i++ {
		author = fmt.Sprintf("sender-%d", i%2)
		if seq, err := admit(t.Context(), fmt.Sprint(i), "hello"); err != nil || seq != int64(i) {
			t.Fatal(seq, err)
		}
	}
	st = New(dir)
	if _, err := admit(t.Context(), "1", "hello"); err == nil {
		t.Fatal("duplicate reassigned to another author")
	}
	author = "sender-1"
	if seq, err := admit(t.Context(), "1", "hello"); err != nil || seq != 1 {
		t.Fatal(seq, err)
	}
	for _, tc := range [][2]string{{"1", "different"}, {"101", "overflow"}, {"", "empty"}} {
		if _, err := admit(t.Context(), tc[0], tc[1]); err == nil {
			t.Fatal(tc)
		}
	}
	if _, err := st.ReserveDelivery("recipient", "1", "another"); err == nil {
		t.Fatal("queue ID reused for direct send")
	}
	q, err := st.ReadAgentQueue("recipient")
	if err != nil || len(q.Items) != 100 {
		t.Fatal(len(q.Items), err)
	}
	for i, row := range q.Items {
		var sender struct{ AccountID string }
		if json.Unmarshal(row.Sender, &sender) != nil || sender.AccountID != fmt.Sprintf("sender-%d", (i+1)%2) || row.ID != fmt.Sprint(i+1) {
			t.Fatal(i, row)
		}
	}
	if err := st.DeleteAgent("recipient"); err != nil {
		t.Fatal(err)
	}
	if status, err := st.MessageDelivery("recipient", "1"); err != nil || status != "unknown" {
		t.Fatal(status, err)
	}
}

func TestAgentQueueInterruptedDispatch(t *testing.T) {
	dir := t.TempDir()
	st := New(dir)
	if err := st.UpsertAgent(AgentRecord{ID: "recipient", Provider: "mock", Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	seq, err := st.AdmitQueuedPrompt(t.Context(), "recipient", "original", "author", []byte(`{"text":"only once"}`), []byte(`{"AccountID":"author"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimQueuedPrompt("recipient", seq, "first"); err != nil {
		t.Fatal(err)
	}
	st = New(dir)
	if err := st.ClaimQueuedPrompt("recipient", seq, "second"); err == nil {
		t.Fatal("re-claimed ambiguous delivery")
	}
	if err := st.CompleteQueuedPrompt("recipient", seq, "other"); err == nil {
		t.Fatal("foreign attempt acknowledged")
	}
	// Simulate a crash after the receipt commits but before queue removal.
	st.SetAtomicWriter(func(path string, data []byte, mode os.FileMode) error {
		if filepath.Base(path) == "queue.json" {
			return errors.New("failed to remove")
		}
		return home.WriteAtomic(path, data, mode)
	})
	if err := st.CompleteQueuedPrompt("recipient", seq, "first"); !errors.Is(err, ErrQueueStorage) {
		t.Fatal(err)
	}
	st = New(dir)
	if got, n, err := st.MessageReceipt("recipient", "original"); err != nil || got != "accepted" || n != seq {
		t.Fatal(got, n, err)
	}
	if q, err := st.ReadAgentQueue("recipient"); err != nil || len(q.Items) != 0 {
		t.Fatal(q, err)
	}
}
