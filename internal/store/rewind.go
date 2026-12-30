package store

import "errors"

var ErrRewindPending = errors.New("review and reconcile this Agent's rewind before sending another prompt")

// RewindAttempt is written before native mutation. Only a terminal outcome or
// verified replacement history can be acknowledged. Digests contain no draft.
type RewindAttempt struct {
	ID           string `json:"id"`
	Host         string `json:"host"`
	Owner        string `json:"owner"`
	Request      string `json:"request"`
	Conversation string `json:"conversation"`
	Files        string `json:"files"`
	Saved        bool   `json:"saved"`
	Prefix       string `json:"prefix,omitempty"`
	Runtime      string `json:"runtime,omitempty"`
}
