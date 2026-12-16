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

func TestDeliveryPruningAndReadFailure(t *testing.T) {
	s := New(t.TempDir())
	if _, err := s.ReserveDelivery("a", "pending", "digest"); err != nil {
		t.Fatal(err)
	}
	rows := []deliveryReceipt{{ID: "pending", Digest: "digest"}}
	for i := range 1024 {
		rows = append(rows, deliveryReceipt{ID: fmt.Sprint(i), Accepted: i < 1023})
	}
	path := s.deliveryPath("a")
	if err := writeJSONArray(path, rows); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishDelivery("a", "1023", true); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"pending": "pending", "0": "unknown", "1023": "accepted"} {
		if got, err := s.MessageDelivery("a", id); err != nil || got != want {
			t.Fatalf("%s: %s %v", id, got, err)
		}
	}
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReserveDelivery("a", "1023", "digest"); err == nil {
		t.Fatal("receipt corruption admitted a duplicate")
	}
}
