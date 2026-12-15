package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

func (x *openCodeExecution) endAdmission() {
	x.submitting = false
	x.pending = nil
	if x.submitted != nil {
		close(x.submitted)
		x.submitted = nil
	}
}

type openCodeProjection struct {
	Outcome string
	Time    struct{ Idle, Busy int64 }
}

func (s *OpenCodeSession) readV2State(ctx context.Context, path string, out any) error {
	// OpenCode 2.5 wraps both the active map and individual sessions in
	// data. Earlier servers return the object directly.
	var raw json.RawMessage
	if err := s.readV2Session(ctx, "/"+path, &raw); err != nil {
		return err
	}
	var envelope struct{ Data json.RawMessage }
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return err
	}
	if envelope.Data != nil {
		raw = envelope.Data
	}
	return json.Unmarshal(raw, out)
}

func (s *OpenCodeSession) readV2Session(ctx context.Context, suffix string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+"/api/session"+suffix, nil)
	if err != nil {
		return err
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("OpenCode session state: %s", resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (s *OpenCodeSession) nativeIdle(ctx context.Context) (bool, error) {
	var active map[string]json.RawMessage
	if err := s.readV2State(ctx, "active", &active); err != nil {
		return false, err
	}
	if active == nil {
		return false, fmt.Errorf("missing OpenCode active sessions")
	}
	_, busy := active[s.sessionID]
	return !busy, nil
}

// Interrupt acknowledges scheduling, not completion. Bound this barrier by
// the prompt dispatch deadline; never post into an execution still stopping.
func (s *OpenCodeSession) prepareReplacement(ctx context.Context, id string) error {
	for {
		idle, err := s.nativeIdle(ctx)
		if err != nil {
			return err
		}
		if idle {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	var info openCodeProjection
	if err := s.readV2State(ctx, url.PathEscape(s.sessionID), &info); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeTurnID != id {
		return context.Canceled
	}
	s.v2Execution.baseline = info.Time.Idle
	return nil
}

// Execution seq orders delivery, not ownership. After an interrupt, require
// an idle projection newer than the pre-dispatch snapshot, even if both old
// started and terminal events arrive after admission. Recover missed SSE too.
func (s *OpenCodeSession) reconcileReplacement(ctx context.Context, id string, terminal *openCodeTerminal) {
	s.mu.Lock()
	baseline := s.v2Execution.baseline
	s.mu.Unlock()
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	idle, err := s.nativeIdle(probe)
	if err != nil || !idle {
		return
	}
	var info openCodeProjection
	if s.readV2State(probe, url.PathEscape(s.sessionID), &info) != nil || info.Time.Idle <= baseline || info.Time.Idle < info.Time.Busy {
		return
	}
	switch info.Outcome {
	case "succeeded":
		s.finishOpenCodeTurnForID(id, nil, false)
	case "failed":
		failure := fmt.Errorf("OpenCode execution failed")
		if terminal != nil && terminal.err != nil {
			failure = terminal.err
		}
		s.finishOpenCodeTurnForID(id, failure, false)
	case "interrupted":
		s.finishOpenCodeTurnForID(id, nil, true)
	}
}
