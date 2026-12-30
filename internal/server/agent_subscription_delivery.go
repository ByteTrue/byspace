package server

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func (s *Server) startFinishNotification(child store.AgentRecord, key, reason string) {
	ids, err := s.recordAgentReports(child, key, reason)
	if err != nil {
		slog.Warn("could not save Agent report", "agentId", child.ID, "error", err)
		return
	}
	for _, id := range ids {
		s.wakeAgentReports(id)
	}
}

// Attachments are derived from the current Agent, never from a stale
// provider callback. An explicit peer survives a change of parent.
func (s *Server) recordAgentReports(child store.AgentRecord, key, reason string) ([]string, error) {
	defer s.beginSubscriptionCommit()()
	rows, err := s.store.AgentSubscriptions()
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 && managedParentID(child) == "" {
		return nil, nil
	}
	target := s.subscriptionAgent(child.ID)
	if target == nil || target.CreatedAt != child.CreatedAt {
		return nil, nil
	}
	parent := managedParentID(*target)
	if parent != "" && parent != child.ID && parent == managedParentID(child) && !slices.ContainsFunc(rows, func(r store.AgentSubscription) bool { return r.Target == child.ID && r.Caller == parent }) {
		if caller := s.subscriptionAgent(parent); caller != nil {
			rows = append(rows, store.AgentSubscription{Caller: parent, CallerCreated: caller.CreatedAt, Target: child.ID, TargetCreated: child.CreatedAt, BoundParent: true})
		}
	}
	var ids []string
	var body string
	for i := range rows {
		r := &rows[i]
		if r.Target != child.ID || r.LastTurn == key || !s.reportAllowed(*r) {
			continue
		}
		if body == "" {
			body = s.formatFinishNotificationBody(child, reason)
		}
		r.Pending = append(r.Pending, store.AgentReport{At: time.Now().UnixNano(), Body: body})
		r.LastTurn = key
		ids = append(ids, r.Caller)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return ids, s.store.SaveAgentSubscriptions(rows)
}

func (s *Server) reportAllowed(r store.AgentSubscription) bool {
	if r.MutedParent || r.Caller == r.Target {
		return false
	}
	caller, target := s.subscriptionAgent(r.Caller), s.subscriptionAgent(r.Target)
	if caller == nil || target == nil || caller.CreatedAt != r.CallerCreated || target.CreatedAt != r.TargetCreated {
		return false
	}
	if r.BoundParent {
		return managedParentID(*target) == r.Caller
	}
	var sender queueSender
	return json.Unmarshal(r.Authority, &sender) == nil && s.subscriptionAllowed(sender, caller, target)
}

func (s *Server) recoverAgentReports() {
	ids, err := s.reconcileAgentReports()
	if err != nil {
		slog.Warn("could not recover Agent reports", "error", err)
		return
	}
	for id := range ids {
		s.wakeAgentReports(id)
	}
}

// A crash before reservation is safe to retry. Once the provider may have
// seen the prompt, only a positive receipt can retire it.
func (s *Server) reconcileAgentReports() (map[string]bool, error) {
	defer s.beginSubscriptionCommit()()
	rows, err := s.store.AgentSubscriptions()
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	changed := false
	for i := range rows {
		r := &rows[i]
		pending := r.Pending[:0]
		for _, report := range r.Pending {
			if report.Attempt != "" {
				status, err := s.store.MessageDelivery(r.Caller, report.Attempt)
				if err != nil {
					return nil, err
				}
				switch status {
				case "accepted":
					changed = true
					continue
				case "unknown":
					report.Attempt = ""
					changed = true
				}
			}
			if report.Attempt == "" {
				ids[r.Caller] = true
			}
			pending = append(pending, report)
		}
		r.Pending = pending
	}
	if changed {
		err = s.store.SaveAgentSubscriptions(rows)
	}
	return ids, err
}

// One quiet window per recipient, including reports arriving while a
// previous batch is waiting on the recipient's turn or approval.
func (s *Server) wakeAgentReports(id string) {
	s.subscriptionsMu.Lock()
	if s.subscriptionWakes == nil {
		s.subscriptionWakes = make(map[string]chan struct{})
	}
	if wake := s.subscriptionWakes[id]; wake != nil {
		defer s.subscriptionsMu.Unlock()
		select {
		case wake <- struct{}{}:
		default:
		}
		return
	}
	wake := make(chan struct{}, 1)
	s.subscriptionWakes[id] = wake
	s.subscriptionsMu.Unlock()
	if !s.startBackgroundTask(func() {
		ctx := s.backgroundContext()
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case <-wake:
				continue
			case <-time.After(2 * time.Second):
			}
			if s.deliverAgentReports(ctx, id) {
				// Only a definite refusal, before an effect, permits one retry.
				s.deliverAgentReports(ctx, id)
			}
			s.subscriptionsMu.Lock()
			select {
			case <-wake:
				s.subscriptionsMu.Unlock()
				continue
			default:
				delete(s.subscriptionWakes, id)
				s.subscriptionsMu.Unlock()
				return
			}
		}
	}) {
		s.subscriptionsMu.Lock()
		defer s.subscriptionsMu.Unlock()
		delete(s.subscriptionWakes, id)
	}
}

func (s *Server) deliverAgentReports(ctx context.Context, id string) (retry bool) {
	rows, err := s.store.AgentSubscriptions()
	if err != nil || !slices.ContainsFunc(rows, func(r store.AgentSubscription) bool {
		return r.Caller == id && len(r.Pending) > 0 && s.reportAllowed(r)
	}) {
		return
	}
	// Avoid even starting a provider for a fenced recipient. The turn
	// reservation checks the live record again before claiming reports.
	if !queueTarget(s.subscriptionAgent(id)) {
		return
	}
	mp, err := s.ensureAgentLoaded(id)
	if err != nil {
		slog.Warn("Agent report recipient unavailable", "agentId", id, "error", err)
		return
	}
	change := s.waitForNotificationTurn(ctx, id, mp)
	if change == nil {
		return
	}
	defer mp.transition.CompareAndSwap(change, nil)
	defer s.releasePromptAdmission(mp)
	batch, err := s.claimAgentReports(ctx, id)
	if err != nil {
		slog.Warn("could not claim Agent reports", "agentId", id, "error", err)
		return
	}
	if batch.id == "" {
		return
	}
	notifyCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	mp.session.SetNextOptimisticMessageID(batch.id)
	stale := !s.batchStillAllowed(id, batch) || notifyCtx.Err() != nil
	if stale {
		mp.session.SetNextOptimisticMessageID("")
	} else {
		change.prompting.Store(true)
		err = s.promptSession(notifyCtx, mp, batch.prompt, nil, batch.id)
	}
	rejected := stale || providers.IsNativePromptRejection(err)
	if err == nil || rejected {
		if saveErr := s.store.FinishDelivery(id, batch.id, !rejected); saveErr != nil {
			slog.Warn("could not acknowledge Agent reports", "error", saveErr)
			return
		}
		if saveErr := s.finishAgentReports(id, batch.id, rejected); saveErr != nil {
			slog.Warn("could not retire Agent reports", "error", saveErr)
		} else if rejected && ctx.Err() == nil {
			retry = true
		}
	}
	if err != nil && ctx.Err() == nil {
		message := fmt.Sprintf("Could not deliver %s (%s): %v", batch.subject, batch.id, err)
		s.appendSystemErrorRow(mp.recordSnapshot(), mp.session, map[string]any{"error": message})
	}
	return retry
}

type reportBatch struct {
	id, prompt, subject string
	count               int
}

// An unsubscribe or scope change can commit while the provider prepares
// the next prompt. Any missing member invalidates the coalesced body.
func (s *Server) batchStillAllowed(id string, batch reportBatch) bool {
	rows, err := s.store.AgentSubscriptions()
	if err != nil {
		return false
	}
	count := 0
	for _, r := range rows {
		if r.Caller != id {
			continue
		}
		for _, p := range r.Pending {
			if p.Attempt == batch.id {
				if !s.reportAllowed(r) {
					return false
				}
				count++
			}
		}
	}
	return count == batch.count
}

func (s *Server) claimAgentReports(ctx context.Context, id string) (reportBatch, error) {
	defer s.beginSubscriptionCommit()()
	rows, err := s.store.AgentSubscriptions()
	if err != nil {
		return reportBatch{}, err
	}
	batch := "notification:" + newMessageID()
	type result struct {
		AgentID string `json:"agentId"`
		Body    string `json:"body"`
		at      int64
	}
	var reports []result
	for i := range rows {
		r := &rows[i]
		if r.Caller != id || len(r.Pending) == 0 || !s.reportAllowed(*r) {
			continue
		}
		for j := range r.Pending {
			report := &r.Pending[j]
			if report.Attempt != "" {
				continue
			}
			report.Attempt = batch
			reports = append(reports, result{r.Target, report.Body, report.At})
		}
	}
	if len(reports) == 0 || ctx.Err() != nil {
		return reportBatch{}, ctx.Err()
	}
	slices.SortStableFunc(reports, func(a, b result) int {
		return cmp.Compare(a.at, b.at)
	})
	// Keep the established single-child envelope. Frame coalesced
	// messages structurally so marker-like text cannot forge another sender.
	body := reports[0].Body
	if len(reports) > 1 {
		encoded, err := json.Marshal(reports)
		if err != nil {
			return reportBatch{}, err
		}
		body = string(encoded)
	}
	prompt := sdk.FormatSystemNotificationPrompt(body)
	if err := s.store.SaveAgentSubscriptions(rows); err != nil {
		return reportBatch{}, err
	}
	accepted, err := s.store.ReserveDelivery(id, batch, fmt.Sprintf("%x", sha256.Sum256([]byte(prompt))))
	if accepted {
		return reportBatch{}, nil
	}
	subject := "Agent reports"
	if len(reports) == 1 {
		subject = "report from Agent " + reports[0].AgentID
	}
	return reportBatch{batch, prompt, subject, len(reports)}, err
}

func (s *Server) finishAgentReports(id, batch string, rejected bool) error {
	defer s.beginSubscriptionCommit()()
	rows, err := s.store.AgentSubscriptions()
	if err != nil {
		return err
	}
	for i := range rows {
		r := &rows[i]
		if r.Caller != id {
			continue
		}
		if rejected {
			for j := range r.Pending {
				if r.Pending[j].Attempt == batch {
					r.Pending[j].Attempt = ""
				}
			}
		} else {
			r.Pending = slices.DeleteFunc(r.Pending, func(p store.AgentReport) bool { return p.Attempt == batch })
		}
	}
	return s.store.SaveAgentSubscriptions(rows)
}
