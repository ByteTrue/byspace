package store

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Receipts retain no prompts or attachments. A pending receipt survives a crash
// between provider dispatch and acknowledgement: replay must not start a second turn.
type deliveryReceipt struct {
	ID       string `json:"id"`
	Digest   string `json:"digest"`
	Accepted bool   `json:"accepted"`
}

func (s *Store) deliveryPath(agentID string) string {
	return filepath.Join(s.homeDir, "deliveries", fmt.Sprintf("%x.json", sha256.Sum256([]byte(agentID))))
}

func (s *Store) MessageDelivery(agentID, messageID string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := readJSONArray[deliveryReceipt](s.deliveryPath(agentID))
	if err != nil {
		return "unknown", err
	}
	for _, row := range rows {
		if row.ID == messageID {
			if row.Accepted {
				return "accepted", nil
			}
			return "pending", nil
		}
	}
	return "unknown", nil
}

// ReserveDelivery returns true only for an already accepted identical submission.
func (s *Store) ReserveDelivery(agentID, messageID, digest string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.deliveryPath(agentID)
	rows, err := readJSONArray[deliveryReceipt](path)
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		if r.ID != messageID {
			continue
		}
		if r.Digest != digest {
			return false, errors.New("message ID already used for different content")
		}
		if !r.Accepted {
			return false, errors.New("message delivery still pending")
		}
		return true, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return false, err
	}
	return false, writeJSONArray(path, append(rows, deliveryReceipt{ID: messageID, Digest: digest}))
}

// FinishDelivery forgets a rejected attempt, allowing an explicit retry. Never
// evict a pending entry while another client is inside Prompt or Steer.
func (s *Store) FinishDelivery(agentID, messageID string, accepted bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.deliveryPath(agentID)
	rows, err := readJSONArray[deliveryReceipt](path)
	if err != nil {
		return err
	}
	for i, r := range rows {
		if r.ID != messageID || r.Accepted {
			continue
		}
		if !accepted {
			rows = append(rows[:i], rows[i+1:]...)
		} else {
			rows[i].Accepted = true
			const limit = 1024
			if len(rows) > limit {
				for j, old := range rows {
					if old.Accepted && j != i {
						rows = append(rows[:j], rows[j+1:]...)
						break
					}
				}
			}
		}
		return writeJSONArray(path, rows)
	}
	return errors.New("pending delivery not found")
}
