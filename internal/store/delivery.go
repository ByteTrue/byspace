package store

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/ByteTrue/byspace/internal/home"
)

// Receipts retain no prompts or attachments. A pending receipt survives a crash
// between provider dispatch and acknowledgement: replay must not start a second turn.
type deliveryReceipt struct {
	Seq      int64  `json:"seq,omitempty"`
	ID       string `json:"id"`
	Digest   string `json:"digest"`
	Accepted bool   `json:"accepted"`
}

func (s *AgentStore) deliveryDir(agentID string) string {
	return filepath.Join(s.homeDir, "deliveries", fmt.Sprintf("%x", sha256.Sum256([]byte(agentID))))
}

func (s *AgentStore) deliveryPath(agentID string) string {
	return s.deliveryDir(agentID) + ".json"
}

// Keep each receipt until agent deletion without rewriting unrelated receipts.
func (s *AgentStore) receiptPath(agentID, messageID string) string {
	return filepath.Join(s.deliveryDir(agentID), fmt.Sprintf("%x.json", sha256.Sum256([]byte(messageID))))
}

// On a miss, check the old per-agent array. A match points into the returned
// slice so FinishDelivery can update it in place. New IDs never grow the array.
func (s *AgentStore) deliveryLocked(agentID, messageID string) (*deliveryReceipt, []deliveryReceipt, error) {
	var r deliveryReceipt
	err := home.ReadJSONFile(s.receiptPath(agentID, messageID), &r)
	if errors.Is(err, os.ErrNotExist) {
		rows, err := readJSONArray[deliveryReceipt](s.deliveryPath(agentID))
		if err != nil {
			return nil, nil, err
		}
		for i := range rows {
			if rows[i].ID == messageID {
				return &rows[i], rows, nil
			}
		}
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if r.ID != messageID {
		return nil, nil, errors.New("delivery receipt ID mismatch")
	}
	return &r, nil, nil
}

func (s *AgentStore) writeReceipt(agentID string, r deliveryReceipt) error {
	return home.WriteJSONFile(s.receiptPath(agentID, r.ID), r, 0600)
}

func (s *AgentStore) MessageDelivery(agentID, messageID string) (string, error) {
	status, _, err := s.MessageReceipt(agentID, messageID)
	return status, err
}

// ReserveDelivery returns true only for an already accepted identical submission.
func (s *AgentStore) ReserveDelivery(agentID, messageID, digest string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, _, err := s.deliveryLocked(agentID, messageID)
	if err != nil {
		return false, err
	}
	if r == nil {
		q, err := s.queueLocked(agentID)
		if err != nil {
			return false, err
		}
		if q.find(messageID) != nil || (q.LastWithdrawal != nil && q.LastWithdrawal.ID == messageID) {
			return false, errors.New("message ID already queued")
		}
		return false, s.writeReceipt(agentID, deliveryReceipt{ID: messageID, Digest: digest})
	}
	if r.Digest != digest {
		return false, errors.New("message ID already used for different content")
	}
	if !r.Accepted {
		return false, errors.New("message delivery still pending")
	}
	return true, nil
}

// FinishDelivery forgets a rejected attempt, allowing an explicit retry. Never
// evict a pending entry while another client is inside Prompt or Steer.
func (s *AgentStore) FinishDelivery(agentID, messageID string, accepted bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, legacy, err := s.deliveryLocked(agentID, messageID)
	if err != nil {
		return err
	}
	if r == nil || r.Accepted {
		return errors.New("pending delivery not found")
	}
	r.Accepted = accepted
	if legacy != nil {
		if !accepted {
			legacy = slices.DeleteFunc(legacy, func(row deliveryReceipt) bool { return row.ID == messageID })
		}
		return writeJSONArray(s.deliveryPath(agentID), legacy)
	}
	if !accepted {
		return os.Remove(s.receiptPath(agentID, messageID))
	}
	return s.writeReceipt(agentID, *r)
}
