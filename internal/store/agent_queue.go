package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ByteTrue/byspace/internal/home"
)

// The queue is the admission receipt until handoff. Completed receipts keep
// only identity, sequence and digest. DeleteAgent owns this entire directory.
type AgentQueue struct {
	AgentID        string           `json:"agentId"`
	Revision       int64            `json:"revision"`
	LastSeq        int64            `json:"lastSeq"`
	Hold           int64            `json:"hold"`
	LastWithdrawal *deliveryReceipt `json:"lastWithdrawal,omitempty"`
	Items          []QueuedPrompt   `json:"items"`
}

type QueuedPrompt struct {
	ID        string          `json:"id"`
	Seq       int64           `json:"seq"`
	Digest    string          `json:"digest"`
	Content   json.RawMessage `json:"content"`
	Sender    json.RawMessage `json:"sender"`
	Promotion string          `json:"promotion,omitempty"`
	Attempt   string          `json:"attempt,omitempty"`
	Revoked   bool            `json:"revoked,omitempty"`
}

var ErrQueueChanged = errors.New("agent queue changed")
var ErrQueueStorage = errors.New("agent queue storage unavailable")

func (s *AgentStore) queuePath(id string) string {
	return filepath.Join(s.deliveryDir(id), "queue.json")
}

func (s *AgentStore) queueLocked(id string) (AgentQueue, error) {
	var q AgentQueue
	err := home.ReadJSONFile(s.queuePath(id), &q)
	if errors.Is(err, os.ErrNotExist) {
		return AgentQueue{AgentID: id}, nil
	}
	if err != nil || q.AgentID != id || q.Revision <= 0 || q.LastSeq <= 0 || q.Hold < 0 || q.Hold > q.Revision || q.Items == nil || len(q.Items) > 100 {
		return AgentQueue{}, ErrQueueStorage
	}
	var prev int64
	for i, row := range q.Items {
		if row.Seq <= prev || row.Seq > q.LastSeq || row.ID == "" || row.Digest == "" || len(row.Content) == 0 || len(row.Sender) == 0 || i > 0 && row.Attempt != "" {
			return AgentQueue{}, ErrQueueStorage
		}
		if row.Promotion != "" {
			if i != 0 || (row.Promotion != "interrupt" && row.Promotion != "steer") {
				return AgentQueue{}, ErrQueueStorage
			}
			continue
		}
		if i > 0 && row.Seq == q.Items[0].Seq {
			return AgentQueue{}, ErrQueueStorage
		}
		prev = row.Seq
	}
	// A crash may leave both the compact terminal receipt and the old
	// dispatch marker. Never make that marker runnable again.
	if len(q.Items) > 0 && q.Items[0].Attempt != "" {
		row := q.Items[0]
		done, _, err := s.deliveryLocked(id, row.ID)
		if err != nil {
			return AgentQueue{}, ErrQueueStorage
		}
		if done != nil {
			if done.Seq != row.Seq || done.Digest != row.Digest || !done.Accepted {
				return AgentQueue{}, ErrQueueStorage
			}
			q.Items = q.Items[1:]
			if len(q.Items) == 0 {
				q.Hold = 0
			}
			q.Revision++
		}
	}
	return q, nil
}

func (s *AgentStore) ReadAgentQueue(id string) (AgentQueue, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.queueLocked(id)
}

const maxQueueBytes = 8 << 20

func (s *AgentStore) saveQueueLocked(q AgentQueue) error {
	// Reserve space beyond the admission limit for holds and dispatch markers.
	return s.writeQueueLocked(q, maxQueueBytes+4096)
}

func (s *AgentStore) writeQueueLocked(q AgentQueue, limit int) error {
	q.Revision++
	data, err := home.EncodeJSON(q)
	if err != nil {
		return ErrQueueStorage
	}
	if len(data) > limit {
		return errors.New("agent queue exceeds storage limit")
	}
	if s.writeAtomic(s.queuePath(q.AgentID), data, 0600) != nil {
		return ErrQueueStorage
	}
	return nil
}

func (q AgentQueue) find(id string) *QueuedPrompt {
	for i := range q.Items {
		if q.Items[i].ID == id {
			return &q.Items[i]
		}
	}
	return nil
}

func (s *AgentStore) AdmitQueuedPrompt(ctx context.Context, agentID, id, actor string, content, sender json.RawMessage) (int64, error) {
	if strings.TrimSpace(id) == "" || id != strings.TrimSpace(id) || len(id) > 256 || !validAgentID(agentID) || actor == "" {
		return 0, errors.New("invalid message identity")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(append([]byte(actor+"\x00"), content...)))
	s.mu.Lock()
	defer s.mu.Unlock()
	q, err := s.queueLocked(agentID)
	if err != nil {
		return 0, err
	}
	r, _, err := s.deliveryLocked(agentID, id)
	if err != nil {
		return 0, ErrQueueStorage
	}
	if q.LastWithdrawal != nil && q.LastWithdrawal.ID == id {
		r = q.LastWithdrawal
	}
	if row := q.find(id); row != nil {
		r = &deliveryReceipt{ID: id, Seq: row.Seq, Digest: row.Digest}
	}
	if r != nil {
		if r.Seq == 0 || digest != r.Digest {
			return 0, errors.New("message ID already used for different content")
		}
		return r.Seq, nil
	}
	// Serialize with archive and deletion, including a request that passed
	// authorization immediately before the target disappeared.
	agents, err := s.scanAgentsLocked(agentScan{targetFile: agentID + ".json"})
	if err != nil {
		return 0, ErrQueueStorage
	}
	active := false
	for _, agent := range agents {
		if agent.ID == agentID && agent.ArchivedAt == nil && !agent.Internal {
			if agent.Rewind != nil {
				return 0, ErrRewindPending
			}
			active = true
			break
		}
	}
	if !active {
		return 0, errors.New("agent unavailable")
	}
	if len(q.Items) >= 100 {
		return 0, errors.New("agent queue is full")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	q.LastSeq++
	q.Items = append(q.Items, QueuedPrompt{ID: id, Seq: q.LastSeq, Digest: digest, Content: content, Sender: sender})
	if err := s.writeQueueLocked(q, maxQueueBytes); err != nil {
		return 0, err
	}
	return q.LastSeq, nil
}

func (s *AgentStore) MessageReceipt(agentID, messageID string) (string, int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, _, err := s.deliveryLocked(agentID, messageID)
	if err != nil {
		return "unknown", 0, err
	}
	if r != nil {
		if r.Accepted {
			return "accepted", r.Seq, nil
		}
		return "pending", 0, nil
	}
	q, err := s.queueLocked(agentID)
	if err != nil {
		return "unknown", 0, err
	}
	if q.LastWithdrawal != nil && q.LastWithdrawal.ID == messageID {
		return "accepted", q.LastWithdrawal.Seq, nil
	}
	if row := q.find(messageID); row != nil {
		return "accepted", row.Seq, nil
	}
	return "unknown", 0, nil
}

// Persist a claim before calling the provider. A new daemon has no proof
// that a missing provider response means non-delivery.
func (s *AgentStore) ClaimQueuedPrompt(id string, seq int64, epoch string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkQueueRewindLocked(id); err != nil {
		return err
	}
	q, err := s.queueLocked(id)
	if err != nil {
		return err
	}
	if epoch == "" || q.Hold != 0 || len(q.Items) == 0 || q.Items[0].Revoked || q.Items[0].Seq != seq || q.Items[0].Attempt != "" {
		return ErrQueueChanged
	}
	q.Items[0].Attempt = epoch
	return s.saveQueueLocked(q)
}

func (s *AgentStore) CompleteQueuedPrompt(id string, seq int64, epoch string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, err := s.queueLocked(id)
	if err != nil {
		return err
	}
	if epoch == "" || len(q.Items) == 0 || q.Items[0].Seq != seq || q.Items[0].Attempt != epoch {
		return ErrQueueChanged
	}
	head := q.Items[0]
	receipt := deliveryReceipt{ID: head.ID, Seq: head.Seq, Digest: head.Digest, Accepted: true}
	if err := s.writeJSONValue(s.receiptPath(id, head.ID), receipt, 0600); err != nil {
		return ErrQueueStorage
	}
	q.Items = q.Items[1:]
	if len(q.Items) == 0 {
		q.Hold = 0
	}
	return s.saveQueueLocked(q)
}

// Stop commits its hold before interruption. A later Stop invalidates a
// previously observed reopen even if the queue was already held.
func (s *AgentStore) HoldAgentQueue(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, err := s.queueLocked(id)
	if err != nil || len(q.Items) == 0 {
		return err
	}
	q.Hold = q.Revision + 1
	return s.saveQueueLocked(q)
}

// Serialize queue edits with the durable rewind guard. A crash can leave
// the guard visible before the separate queue hold has been written.
func (s *AgentStore) checkQueueRewindLocked(id string) error {
	agents, readErr := s.scanAgentsLocked(agentScan{targetFile: id + ".json"})
	if readErr != nil {
		return readErr
	}
	for _, rec := range agents {
		if rec.ID == id && rec.Rewind != nil {
			return ErrRewindPending
		}
	}
	return nil
}

func (s *AgentStore) ReopenAgentQueue(id string, revision int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, err := s.queueLocked(id)
	if err != nil {
		return err
	}
	if err := s.checkQueueRewindLocked(id); err != nil {
		return err
	}
	if !q.Reopenable() || revision != q.Revision {
		return ErrQueueChanged
	}
	q.Hold = 0
	return s.saveQueueLocked(q)
}

func (q AgentQueue) Reopenable() bool {
	return q.Hold != 0 && len(q.Items) > 0 && !q.Items[0].Revoked && q.Items[0].Attempt == ""
}

// If a provider refused before accepting a prompt, retain the original
// order. Ambiguous attempts stay fenced, even across an explicit reopen.
func (s *AgentStore) FailQueuedPrompt(id string, seq int64, epoch string, uncertain bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, err := s.queueLocked(id)
	if err != nil {
		return err
	}
	if len(q.Items) == 0 || q.Items[0].Seq != seq || q.Items[0].Attempt != epoch {
		return ErrQueueChanged
	}
	q.Items[0].Attempt = ""
	if uncertain {
		q.Items[0].Attempt = "unknown"
	}
	q.Hold = q.Revision + 1
	return s.saveQueueLocked(q)
}

// Session scopes expire with the socket. Keep a denied admission inert even
// after the session registry is gone or its owner reconnects elsewhere.
func (s *AgentStore) RevokeQueuedSender(id, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, err := s.queueLocked(id)
	if err != nil {
		return err
	}
	changed := false
	for i, row := range q.Items {
		var sender struct{ SessionID string }
		if json.Unmarshal(row.Sender, &sender) != nil {
			return ErrQueueStorage
		}
		if sender.SessionID == sessionID && !row.Revoked {
			q.Items[i].Revoked = true
			if i == 0 {
				q.Hold = q.Revision + 1
			}
			changed = true
		}
	}
	if changed {
		return s.saveQueueLocked(q)
	}
	return nil
}

// Commit removal and its admission receipt together. Before replacing the
// previous receipt, archive it by ID. A crash between writes can only leave
// two identical receipts, never a runnable duplicate or an unreserved ID.
func (s *AgentStore) WithdrawQueuedPrompt(id, messageID string) (QueuedPrompt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkQueueRewindLocked(id); err != nil {
		return QueuedPrompt{}, err
	}
	q, err := s.queueLocked(id)
	if err != nil {
		return QueuedPrompt{}, err
	}
	for i, row := range q.Items {
		if row.ID != messageID {
			continue
		}
		if row.Attempt != "" || row.Promotion != "" && q.Hold == 0 {
			return QueuedPrompt{}, ErrQueueChanged
		}
		if old := q.LastWithdrawal; old != nil {
			if err := s.writeJSONValue(s.receiptPath(id, old.ID), old, 0600); err != nil {
				return QueuedPrompt{}, ErrQueueStorage
			}
		}
		q.LastWithdrawal = &deliveryReceipt{ID: row.ID, Digest: row.Digest, Seq: row.Seq, Accepted: true}
		q.Items = append(q.Items[:i], q.Items[i+1:]...)
		if len(q.Items) == 0 {
			q.Hold = 0
		}
		if err := s.saveQueueLocked(q); err != nil {
			return QueuedPrompt{}, err
		}
		return row, nil
	}
	return QueuedPrompt{}, ErrQueueChanged
}

// Only one promoted head may depart from admission order. Its immutable
// sequence, payload and sender still identify the original admission.
func (s *AgentStore) PromoteQueuedPrompt(id, messageID, behavior string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkQueueRewindLocked(id); err != nil {
		return err
	}
	q, err := s.queueLocked(id)
	if err != nil {
		return err
	}
	if (behavior != "interrupt" && behavior != "steer") || q.Hold != 0 || len(q.Items) == 0 || q.Items[0].Attempt != "" || q.Items[0].Promotion != "" || q.Items[0].Revoked {
		return ErrQueueChanged
	}
	for i, row := range q.Items {
		// Promotion must not move a turn across a provider boundary.
		var content struct {
			ProviderSwitch json.RawMessage `json:"providerSwitch"`
		}
		if json.Unmarshal(row.Content, &content) != nil {
			return ErrQueueStorage
		}
		if len(content.ProviderSwitch) > 0 && (i != 0 || row.ID != messageID || behavior != "interrupt") {
			return ErrQueueChanged
		}
		if row.ID == messageID && !row.Revoked {
			copy(q.Items[1:i+1], q.Items[:i])
			row.Promotion = behavior
			q.Items[0] = row
			return s.saveQueueLocked(q)
		}
	}
	return ErrQueueChanged
}
