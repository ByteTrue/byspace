package store

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
)

func TestDeliverySurvivesReopenAndDelete(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	reserve := func(id string) {
		t.Helper()
		if replay, err := s.ReserveDelivery("a", id, "digest"); err != nil || replay {
			t.Fatalf("reserve %q: %v %v", id, replay, err)
		}
	}
	reserve("in-progress")
	reserve("done")
	if err := s.FinishDelivery("a", "done", true); err != nil {
		t.Fatal(err)
	}
	s = New(dir)
	for id, want := range map[string]string{"done": "accepted", "in-progress": "pending", "other": "unknown"} {
		if got, err := s.MessageDelivery("a", id); err != nil || got != want {
			t.Fatalf("%s: %s %v", id, got, err)
		}
	}
	if replay, err := s.ReserveDelivery("a", "done", "digest"); !replay || err != nil {
		t.Fatal(replay, err)
	}
	if _, err := s.ReserveDelivery("a", "in-progress", "digest"); err == nil {
		t.Fatal("replayed uncertain send")
	}
	if err := s.FinishDelivery("a", "in-progress", false); err != nil {
		t.Fatal(err)
	}
	reserve("in-progress")
	if err := s.DeleteAgent("a"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.MessageDelivery("a", "done"); err != nil || got != "unknown" {
		t.Fatal(got, err)
	}
}

func TestDeliveryOnlyOneClientOwnsDispatch(t *testing.T) {
	s := New(t.TempDir())
	var sent atomic.Int32
	var clients sync.WaitGroup
	for range 12 {
		clients.Go(func() {
			replay, err := s.ReserveDelivery("a", "same", "same")
			if err == nil && !replay {
				sent.Add(1)
			}
		})
	}
	clients.Wait()
	if sent.Load() != 1 {
		t.Fatalf("%d submissions admitted", sent.Load())
	}
}

func TestDeliveryReplayAfter1024LaterSends(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	for i := range 1025 {
		id := fmt.Sprint(i)
		if replay, err := s.ReserveDelivery("a", id, "digest"); err != nil || replay {
			t.Fatalf("reserve %s: replay=%v err=%v", id, replay, err)
		}
		if err := s.FinishDelivery("a", id, true); err != nil {
			t.Fatalf("accept %s: %v", id, err)
		}
	}
	check := func(s *Store) {
		t.Helper()
		if replay, err := s.ReserveDelivery("a", "0", "digest"); err != nil || !replay {
			t.Fatalf("first send: replay=%v err=%v", replay, err)
		}
		if got, err := s.MessageDelivery("a", "0"); err != nil || got != "accepted" {
			t.Fatalf("first send: status=%s err=%v", got, err)
		}
		if _, err := s.ReserveDelivery("a", "0", "changed"); err == nil {
			t.Fatal("first ID reused for different content")
		}
	}
	check(s)
	check(New(dir))
}

func TestDeliveryExistingReceipts(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	rows := []deliveryReceipt{{ID: "pending", Digest: "digest"}, {ID: "rejected", Digest: "digest"}}
	for i := range 1024 {
		rows = append(rows, deliveryReceipt{ID: fmt.Sprint(i), Digest: "digest", Accepted: i < 1023})
	}
	if err := writeJSONArray(s.deliveryPath("a"), rows); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReserveDelivery("a", "pending", "digest"); err == nil {
		t.Fatal("replayed uncertain send")
	}
	if err := s.FinishDelivery("a", "1023", true); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishDelivery("a", "rejected", false); err != nil {
		t.Fatal(err)
	}
	s = New(dir)
	for id, want := range map[string]string{"pending": "pending", "0": "accepted", "1023": "accepted", "rejected": "unknown"} {
		if got, err := s.MessageDelivery("a", id); err != nil || got != want {
			t.Fatalf("%s: %s %v", id, got, err)
		}
	}
	if replay, err := s.ReserveDelivery("a", "rejected", "digest"); err != nil || replay {
		t.Fatal(replay, err)
	}
	if replay, err := s.ReserveDelivery("a", "0", "digest"); err != nil || !replay {
		t.Fatal(replay, err)
	}
	if err := s.DeleteAgent("a"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.MessageDelivery("a", "0"); err != nil || got != "unknown" {
		t.Fatal(got, err)
	}
}

func TestDeliveryReadFailure(t *testing.T) {
	s := New(t.TempDir())
	if _, err := s.ReserveDelivery("a", "new", "digest"); err != nil {
		t.Fatal(err)
	}
	for id, path := range map[string]string{"new": s.receiptPath("a", "new"), "existing": s.deliveryPath("a")} {
		if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ReserveDelivery("a", id, "digest"); err == nil {
			t.Fatalf("%s: receipt corruption admitted a duplicate", id)
		}
	}
}
