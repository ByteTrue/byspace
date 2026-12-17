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

func TestChiefInboxNextReviewKnowsDraftWasWithheld(t *testing.T) {
	home := t.TempDir()
	s := New(home)
	receive := func(worker, turn string) {
		t.Helper()
		if added, err := s.ReceiveChiefInbox(ChiefInboxEvent{ChiefID: "main", AgentID: worker, Kind: "completed", TurnID: turn}, ""); err != nil || !added {
			t.Fatalf("receive: %v %v", added, err)
		}
	}
	receive("worker", "original")
	if items, err := s.ClaimChiefInbox("main", "first", nil); err != nil || len(items) != 1 {
		t.Fatalf("first claim: %+v %v", items, err)
	}
	receive("other", "independent")
	receive("worker", "repair")
	if added, err := s.ReceiveChiefInbox(ChiefInboxEvent{ChiefID: "main", AgentID: "worker", Kind: "permission", RequestID: "answered"}, ""); err != nil || !added {
		t.Fatalf("permission: %v %v", added, err)
	}
	if publish, err := s.RecordChiefInboxResult("first", "private draft", true, nil); err != nil || publish {
		t.Fatalf("superseded result: %v %v", publish, err)
	}
	if err := s.FinishChiefInbox("first", true); err != nil {
		t.Fatal(err)
	}
	s = New(home)
	if err := s.RecoverChiefInbox(); err != nil {
		t.Fatal(err)
	}
	// A direct user answer can retire a newer permission before the repair is reviewed.
	if _, err := s.ListChiefInbox(func(items []ChiefInboxEvent) (map[string]bool, error) {
		stale := map[string]bool{}
		for _, item := range items {
			if item.RequestID == "answered" {
				stale[item.EventID] = true
			}
		}
		return stale, nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		worker   string
		withheld bool
	}{{"other", false}, {"worker", true}} {
		items, err := s.ClaimChiefInbox("main", tc.worker, nil)
		if err != nil || len(items) != 1 || items[0].AgentID != tc.worker {
			t.Fatalf("claim: %+v %v", items, err)
		}
		if items[0].PriorDraftWithheld != tc.withheld {
			t.Fatalf("wrong delivery evidence: %+v", items[0])
		}
		if publish, err := s.RecordChiefInboxResult(tc.worker, "verified", true, nil); err != nil || !publish {
			t.Fatalf("delivery: %v %v", publish, err)
		}
		if err := s.FinishChiefInbox(tc.worker, true); err != nil {
			t.Fatal(err)
		}
	}
	if pending, err := s.ListChiefInbox(nil); err != nil || len(pending) != 0 {
		t.Fatalf("pending: %v %v", pending, err)
	}
}

func TestChiefInboxWithheldAfterApprovalPruned(t *testing.T) {
	home := t.TempDir()
	s := New(home)
	receive := func(event ChiefInboxEvent) {
		t.Helper()
		event.ChiefID, event.AgentID, event.AdoptionID = "main", "worker", "first"
		if added, err := s.ReceiveChiefInbox(event, ""); err != nil || !added {
			t.Fatalf("receive: %v %v", added, err)
		}
	}
	receive(ChiefInboxEvent{Kind: "completed", TurnID: "original"})
	if items, err := s.ClaimChiefInbox("main", "initial", nil); err != nil || len(items) != 1 {
		t.Fatalf("first claim: %+v %v", items, err)
	}
	receive(ChiefInboxEvent{Kind: "permission", RequestID: "approval"})
	if publish, err := s.RecordChiefInboxResult("initial", "private draft", true, nil); err != nil || publish {
		t.Fatalf("superseded result: %v %v", publish, err)
	}
	if err := s.FinishChiefInbox("initial", true); err != nil {
		t.Fatal(err)
	}
	pending, err := s.ListChiefInbox(func(items []ChiefInboxEvent) (map[string]bool, error) {
		if len(items) != 1 || items[0].RequestID != "approval" {
			t.Fatalf("expected only the approval: %+v", items)
		}
		return map[string]bool{items[0].EventID: true}, nil
	})
	if err != nil || len(pending) != 0 {
		t.Fatalf("after answering approval: %+v %v", pending, err)
	}
	s = New(home)
	if err := s.RecoverChiefInbox(); err != nil {
		t.Fatal(err)
	}
	receive(ChiefInboxEvent{Kind: "completed", TurnID: "later"})
	items, err := s.ClaimChiefInbox("main", "next", nil)
	if err != nil || len(items) != 1 || !items[0].PriorDraftWithheld {
		t.Fatalf("missing withheld draft evidence: %+v %v", items, err)
	}
	if publish, err := s.RecordChiefInboxResult("next", "verified", true, nil); err != nil || !publish {
		t.Fatalf("delivery: %v %v", publish, err)
	}
	if err := s.FinishChiefInbox("next", true); err != nil {
		t.Fatal(err)
	}
	receive(ChiefInboxEvent{Kind: "completed", TurnID: "follow-up"})
	items, err = s.ClaimChiefInbox("main", "follow-up", nil)
	if err != nil || len(items) != 1 || items[0].PriorDraftWithheld {
		t.Fatalf("repeated withheld draft evidence: %+v %v", items, err)
	}
}

func TestChiefInboxWithheldSurvivesAnswerDuringReview(t *testing.T) {
	home := t.TempDir()
	s := New(home)
	receive := func(kind, turn, request string) {
		t.Helper()
		added, err := s.ReceiveChiefInbox(ChiefInboxEvent{ChiefID: "main", AgentID: "worker", Kind: kind, TurnID: turn, RequestID: request}, "")
		if err != nil || !added {
			t.Fatalf("receive %s: %v %v", turn, added, err)
		}
	}
	receive("completed", "build", "")
	if items, err := s.ClaimChiefInbox("main", "draft", nil); err != nil || len(items) != 1 {
		t.Fatalf("claim draft: %+v %v", items, err)
	}
	receive("permission", "fix", "allow")
	if publish, err := s.RecordChiefInboxResult("draft", "superseded", true, nil); err != nil || publish {
		t.Fatalf("published draft: %v %v", publish, err)
	}
	if err := s.FinishChiefInbox("draft", true); err != nil {
		t.Fatal(err)
	}
	pending, err := s.ClaimChiefInbox("main", "approval", nil)
	if err != nil || len(pending) != 1 || !pending[0].PriorDraftWithheld {
		t.Fatalf("approval review: %+v %v", pending, err)
	}
	answered := func([]ChiefInboxEvent) (map[string]bool, error) {
		return map[string]bool{pending[0].EventID: true}, nil
	}
	if publish, err := s.RecordChiefInboxResult("approval", "obsolete question", true, answered); err != nil || publish {
		t.Fatalf("published stale question: %v %v", publish, err)
	}
	s = New(home)
	receive("completed", "fix", "")
	items, err := s.ClaimChiefInbox("main", "result", nil)
	if err != nil || len(items) != 1 || !items[0].PriorDraftWithheld {
		t.Fatalf("missing evidence after answer during review: %+v %v", items, err)
	}
}

func TestChiefInboxWithheldDoesNotFollowReadoption(t *testing.T) {
	s := New(t.TempDir())
	event := ChiefInboxEvent{ChiefID: "main", AgentID: "worker", AdoptionID: "old", Kind: "completed", TurnID: "build"}
	if added, err := s.ReceiveChiefInbox(event, ""); err != nil || !added {
		t.Fatalf("old completion: %v %v", added, err)
	}
	if items, err := s.ClaimChiefInbox("main", "old", nil); err != nil || len(items) != 1 {
		t.Fatalf("first claim: %+v %v", items, err)
	}
	// Detach and re-adopt the same Worker while the original draft is in flight.
	event.AdoptionID = "new"
	if added, err := s.ReceiveChiefInbox(event, ""); err != nil || !added {
		t.Fatalf("new completion: %v %v", added, err)
	}
	if publish, err := s.RecordChiefInboxResult("old", "old draft", true, nil); err != nil || publish {
		t.Fatalf("superseded result: %v %v", publish, err)
	}
	items, err := s.ClaimChiefInbox("main", "new", nil)
	if err != nil || len(items) != 1 || items[0].AdoptionID != "new" || items[0].PriorDraftWithheld {
		t.Fatalf("unexpected evidence after re-adoption: %+v %v", items, err)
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
