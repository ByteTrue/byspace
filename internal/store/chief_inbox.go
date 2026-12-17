package store

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
)

// Keep source references outside the editable workspace. The source timeline remains
// authoritative for message contents and the outcome of any tool use.
type ChiefInboxEvent struct {
	Invalidated        bool   `json:"invalidated,omitempty"`
	PriorDraftWithheld bool   `json:"priorDraftWithheld,omitempty"`
	Earlier            int    `json:"earlier,omitempty"`
	ChiefID            string `json:"chiefId"`
	AdoptionID         string `json:"adoptionId,omitempty"`
	AgentID            string `json:"agentId"`
	TurnID             string `json:"turnId,omitempty"`
	RequestID          string `json:"requestId,omitempty"`
	MessageID          string `json:"messageId,omitempty"`
	Delivery           string `json:"delivery,omitempty"`
	ResultDigest       string `json:"resultDigest,omitempty"`
	BatchID            string `json:"batchId,omitempty"`
	EventID            string `json:"eventId"`
	Kind               string `json:"kind"`
	State              string `json:"state"`
	At                 string `json:"at"`
}

type inboxOwner struct {
	ChiefID    string `json:"chiefId"`
	AdoptionID string `json:"adoptionId,omitempty"`
}

type inboxFile struct {
	Withheld map[string]inboxOwner `json:"withheld,omitempty"`
	Running  []ChiefInboxEvent     `json:"running,omitempty"`
	Items    []ChiefInboxEvent     `json:"items"`
	Seen     []string              `json:"seen"`
}

// Association and live permission checks need the agent registry and provider.
// Run them outside Store.mu, retrying against the new file if mail changed.
type InactiveInboxEvents func([]ChiefInboxEvent) (map[string]bool, error)

func (s *Store) updateInbox(inactive InactiveInboxEvents, change func(*inboxFile) bool) error {
	path := filepath.Join(s.homeDir, "chief-inbox.json")
	for {
		s.mu.RLock()
		revision := s.inboxRevision
		data, err := os.ReadFile(path)
		s.mu.RUnlock()
		var f inboxFile
		if err == nil {
			if err := json.Unmarshal(data, &f); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		dirty := false
		if inactive != nil && len(f.Items) > 0 {
			stale, err := inactive(f.Items)
			if err != nil {
				return err
			}
			if len(stale) > 0 {
				f.prune(stale)
				dirty = true
			}
		}
		s.mu.Lock()
		if revision != s.inboxRevision {
			s.mu.Unlock()
			continue
		}
		defer s.mu.Unlock()
		if !change(&f) && !dirty {
			return nil
		}
		data, err = json.Marshal(f)
		if err != nil {
			return err
		}
		if err := home.WriteAtomic(path, data, 0600); err != nil {
			return err
		}
		s.inboxRevision++
		return nil
	}
}

func (f *inboxFile) prune(stale map[string]bool) {
	invalidated := map[string]bool{}
	f.Items = slices.DeleteFunc(f.Items, func(item ChiefInboxEvent) bool {
		if !stale[item.EventID] {
			return false
		}
		if item.State == "processing" {
			invalidated[item.BatchID] = true
		}
		return true
	})
	// A list or heartbeat can prune a resolved permission before the draft arrives.
	// Preserve the invalidation on any surviving references until the turn ends.
	for i, item := range f.Items {
		if invalidated[item.BatchID] {
			f.Items[i].Invalidated = true
		}
	}
}

// Keep exact batches for review. Only compact unclaimed changes.
func (f *inboxFile) boundBacklog(source string) {
	count, first := 0, 0
	for i := len(f.Items) - 1; i >= 0; i-- {
		item := &f.Items[i]
		if item.AgentID != source || item.State != "pending" {
			continue
		}
		count++
		if count <= 64 {
			first = i
			continue
		}
		f.Items[first].Earlier += item.Earlier + 1
		f.Items[first].PriorDraftWithheld = f.Items[first].PriorDraftWithheld || item.PriorDraftWithheld
		item.EventID = ""
	}
	f.Items = slices.DeleteFunc(f.Items, func(item ChiefInboxEvent) bool { return item.EventID == "" })
}

func (s *Store) ReceiveChiefInbox(item ChiefInboxEvent, runtimeID string) (bool, error) {
	item.State = "pending"
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(item.ChiefID+"\x00"+item.AgentID+"\x00"+item.TurnID+"\x00"+item.Kind+"\x00"+item.RequestID+"\x00"+item.MessageID)))
	if item.AdoptionID != "" {
		key = fmt.Sprintf("%x", sha256.Sum256([]byte(item.AdoptionID+key)))
	}
	// Pi's turn_1 is local to a runtime. Also remember the unqualified key
	// so a replay without a fresh start cannot impersonate a new turn.
	item.EventID = key
	if runtimeID != "" {
		item.EventID = fmt.Sprintf("%x", sha256.Sum256([]byte(runtimeID+key)))
	}
	added := false
	err := s.updateInbox(nil, func(f *inboxFile) bool {
		if slices.Contains(f.Seen, item.EventID) || slices.ContainsFunc(f.Items, func(e ChiefInboxEvent) bool { return e.EventID == item.EventID }) {
			return false
		}
		// The start marker and terminal event change in the same atomic write.
		if item.Kind != "message" && item.Kind != "permission" {
			f.Running = slices.DeleteFunc(f.Running, func(start ChiefInboxEvent) bool {
				return start.AgentID == item.AgentID && (item.Kind == "started" || item.Kind == "interrupted" || start.TurnID == item.TurnID)
			})
		}
		if item.Kind == "started" {
			f.Running = append(f.Running, item)
			return true
		}
		f.Items = append(f.Items, item)
		if key != item.EventID {
			f.Seen = append(f.Seen, key)
		}
		f.Seen = append(f.Seen, item.EventID)
		if len(f.Seen) > 1024 {
			f.Seen = f.Seen[len(f.Seen)-1024:]
		}

		f.boundBacklog(item.AgentID)
		added = true
		return true
	})
	return added, err
}

// RecoverChiefInbox never resubmits a claimed turn. A saved local result
// with no external delivery required is already complete.
func (s *Store) RecoverChiefInbox() error {
	return s.updateInbox(nil, func(f *inboxFile) bool {
		dirty := len(f.Running) > 0
		for _, start := range f.Running {
			start.Kind = "interrupted"
			start.At = time.Now().UTC().Format(time.RFC3339Nano)
			f.Items = append(f.Items, start)
		}
		f.Running = nil

		f.Items = slices.DeleteFunc(f.Items, func(item ChiefInboxEvent) bool {
			if item.State != "processing" {
				return false
			}
			dirty = true
			return item.ResultDigest != "" && item.Delivery == ""
		})
		for i, item := range f.Items {
			if item.State == "processing" {
				f.Items[i].State = "review"
			}
		}
		return dirty
	})
}

func (s *Store) ListChiefInbox(inactive InactiveInboxEvents) ([]ChiefInboxEvent, error) {
	var items []ChiefInboxEvent
	err := s.updateInbox(inactive, func(f *inboxFile) bool { items = f.Items; return false })
	return items, err
}

func (s *Store) ClaimChiefInbox(id, batch string, inactive InactiveInboxEvents) ([]ChiefInboxEvent, error) {
	var items []ChiefInboxEvent
	err := s.updateInbox(inactive, func(f *inboxFile) bool {
		// One delegation per turn keeps a stale answer or a detached worker
		// from invalidating delivery for an unrelated result.
		source := ""
		for _, item := range f.Items {
			if item.ChiefID == id && item.State == "pending" && item.Kind != "message" {
				source = item.AgentID
				break
			}
		}

		for i := range f.Items {
			item := &f.Items[i]
			if item.AgentID != source || item.ChiefID != id || item.State != "pending" {
				continue
			}
			if owner, ok := f.Withheld[source]; ok {
				if owner.ChiefID == id && owner.AdoptionID == item.AdoptionID {
					// A claimed permission can still be answered and pruned before settlement.
					item.PriorDraftWithheld = true
				} else {
					delete(f.Withheld, source)
				}
			}
			item.State = "processing"
			item.BatchID = batch
			items = append(items, *item)
		}

		return len(items) > 0
	})
	return items, err
}

// Record the result before any external delivery. A crash after this point
// either has a local receipt or leaves a visible, uncertain delivery. The
// batch ID is also the optimistic message ID in the Chief timeline.
func (s *Store) RecordChiefInboxResult(batch, text string, notify bool, inactive InactiveInboxEvents) (bool, error) {
	publish := false
	err := s.updateInbox(inactive, func(f *inboxFile) bool {
		var source ChiefInboxEvent
		for _, item := range f.Items {
			if item.BatchID == batch && item.State == "processing" && item.ResultDigest == "" {
				source = item
				break
			}
		}
		if source.AgentID == "" {
			return false
		}
		publish = notify
		// An answered permission may leave the inbox empty before the next
		// completion. Keep the delivery fact on the association, not the event.
		if notify && slices.ContainsFunc(f.Items, func(item ChiefInboxEvent) bool {
			return item.AgentID == source.AgentID && item.State == "pending"
		}) {
			if f.Withheld == nil {
				f.Withheld = make(map[string]inboxOwner)
			}
			f.Withheld[source.AgentID] = inboxOwner{source.ChiefID, source.AdoptionID}
			publish = false
		} else if source.PriorDraftWithheld && !source.Invalidated {
			// Consume the notice atomically with the result, including a deliberate
			// silent result. Uncertain external delivery has its own receipt.
			delete(f.Withheld, source.AgentID)
		}
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
		for i, item := range f.Items {
			if item.BatchID != batch || item.State != "processing" {
				continue
			}
			if item.Invalidated {
				f.Items[i].State = "review"
				publish = false
				continue
			}
			f.Items[i].ResultDigest = digest
			if publish {
				f.Items[i].Delivery = "unknown"
			}
		}
		return true
	})
	return publish && err == nil, err
}

// Acknowledgment confirms manual reconciliation. Never requeue the batch or
// clear its deduplication keys, even if the original delivery is uncertain.
func (s *Store) AcknowledgeChiefInbox(batch string, inactive InactiveInboxEvents) error {
	if batch == "" {
		return errors.New("batchId is required")
	}
	found := false
	err := s.updateInbox(inactive, func(f *inboxFile) bool {
		before := len(f.Items)
		f.Items = slices.DeleteFunc(f.Items, func(item ChiefInboxEvent) bool { return item.State == "review" && item.BatchID == batch })
		found = len(f.Items) != before
		return found
	})
	if err != nil {
		return err
	}
	if !found {
		return errors.New("no review with that batchId. Check byspace chief inbox --json")
	}
	return nil
}

func (s *Store) FinishChiefInbox(batch string, success bool) error {
	return s.updateInbox(nil, func(f *inboxFile) bool {
		if success {
			before := len(f.Items)
			f.Items = slices.DeleteFunc(f.Items, func(item ChiefInboxEvent) bool {
				return item.BatchID == batch && item.State == "processing" && item.ResultDigest != ""
			})
			return len(f.Items) != before
		}
		handled := false
		for i, item := range f.Items {
			if item.BatchID == batch && item.State == "processing" {
				handled = true
				f.Items[i].State = "review"
			}
		}
		return handled
	})
}
