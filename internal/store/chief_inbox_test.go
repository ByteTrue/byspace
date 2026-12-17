package store

import "testing"

func TestChiefInboxCorrectionDuringResultValidation(t *testing.T) {
	home := t.TempDir()
	s := New(home)
	completed := ChiefInboxEvent{ChiefID: "chief", AgentID: "worker", Kind: "completed", TurnID: "build"}
	if added, err := s.ReceiveChiefInbox(completed, ""); err != nil || !added {
		t.Fatalf("receive completion: %v, %v", added, err)
	}
	if items, err := s.ClaimChiefInbox("chief", "batch", nil); err != nil || len(items) != 1 {
		t.Fatalf("claim: %v, %v", items, err)
	}
	// Interleave a correction between reading the batch and committing its result.
	publish, err := s.RecordChiefInboxResult("batch", "old report", true, func(items []ChiefInboxEvent) (map[string]bool, error) {
		if len(items) == 1 {
			_, err := s.ReceiveChiefInbox(ChiefInboxEvent{ChiefID: "chief", AgentID: "worker", Kind: "message", MessageID: "correction"}, "")
			return nil, err
		}
		return nil, nil
	})
	if err != nil || publish {
		t.Fatalf("published superseded report: %v, %v", publish, err)
	}
	// Simulate a crash before the local receipt was acknowledged.
	reopened := New(home)
	if err := reopened.RecoverChiefInbox(); err != nil {
		t.Fatal(err)
	}
	items, err := reopened.ListChiefInbox(nil)
	if err != nil || len(items) != 1 || items[0].MessageID != "correction" || items[0].State != "pending" {
		t.Fatalf("expected only the later correction: %v, %v", items, err)
	}
}

func TestChiefInboxDeliveryReservationSurvivesReopen(t *testing.T) {
	home := t.TempDir()
	s := New(home)
	completed := ChiefInboxEvent{ChiefID: "chief", AgentID: "worker", Kind: "completed", TurnID: "build"}
	if _, err := s.ReceiveChiefInbox(completed, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimChiefInbox("chief", "batch", nil); err != nil {
		t.Fatal(err)
	}
	if publish, err := s.RecordChiefInboxResult("batch", "report", true, nil); err != nil || !publish {
		t.Fatalf("reserve delivery: %v, %v", publish, err)
	}
	if publish, err := s.RecordChiefInboxResult("batch", "duplicate", true, nil); err != nil || publish {
		t.Fatalf("duplicate delivery reservation: %v, %v", publish, err)
	}
	reopened := New(home)
	if err := reopened.RecoverChiefInbox(); err != nil {
		t.Fatal(err)
	}
	items, err := reopened.ListChiefInbox(nil)
	if err != nil || len(items) != 1 || items[0].State != "review" || items[0].Delivery != "unknown" || items[0].ResultDigest == "" {
		t.Fatalf("missing review evidence: %v, %v", items, err)
	}
	if err := reopened.AcknowledgeChiefInbox("batch", nil); err != nil {
		t.Fatal(err)
	}
	again := New(home)
	if added, err := again.ReceiveChiefInbox(completed, ""); err != nil || added {
		t.Fatalf("replayed acknowledged work: %v, %v", added, err)
	}
	if items, err := again.ListChiefInbox(nil); err != nil || len(items) != 0 {
		t.Fatalf("review remained after ack: %v, %v", items, err)
	}
}
