package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

var ompControllableJobID = regexp.MustCompile(`^[A-Za-z0-9_.:-]+$`)

// ManageBackgroundTerminal keeps display filtering separate from the full safety
// snapshot. A detected native cancelAsyncJob context is controlled through the
// generated extension's private mailbox, never a model prompt or shell command.
func (s *OMPManagedSession) ManageBackgroundTerminal(ctx context.Context, taskID string) ([]sdk.BackgroundTask, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if taskID != "" {
		return s.stopOMPBackgroundJob(ctx, taskID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ompBackgroundTasksLocked()
}

func (s *OMPManagedSession) ompBackgroundTasksLocked() ([]sdk.BackgroundTask, error) {
	if s.closed || s.status == "closed" {
		return nil, fmt.Errorf("OMP session is closed")
	}
	if !s.backgroundWork.observed {
		return nil, nil
	}
	if !s.backgroundWork.valid {
		return nil, fmt.Errorf("OMP background-job inventory is invalid")
	}
	control := s.backgroundWork.control
	canStop := control != nil && s.backgroundControlDir != "" && s.sessionID != "" && control.SessionID == s.sessionID
	tasks := make([]sdk.BackgroundTask, 0, len(s.backgroundWork.jobs))
	for _, job := range s.backgroundWork.jobs {
		if job.Type == "task" {
			continue
		} // Native subagents retain their own track and collection veto.
		kind := job.Type
		if kind == "bash" {
			kind = "shell"
		}
		description := job.Intent
		if description == "" {
			description = job.Label
		}
		tasks = append(tasks, sdk.BackgroundTask{ID: job.ID, Kind: kind, Command: job.Command, Description: optionalBackgroundString(description), Status: "running", NativeSessionID: s.sessionID, CanStop: canStop && ompControllableJobID.MatchString(job.ID)})
	}
	return tasks, nil
}

type ompBackgroundStopRequest struct {
	Version    int    `json:"v"`
	RequestID  string `json:"requestId"`
	Generation string `json:"generation"`
	SessionID  string `json:"sessionId"`
	JobID      string `json:"jobId"`
}

type ompBackgroundStopResponse struct {
	Version    int    `json:"v"`
	RequestID  string `json:"requestId"`
	Generation string `json:"generation"`
	SessionID  string `json:"sessionId"`
	Accepted   bool   `json:"accepted"`
	Error      string `json:"error"`
}

func readOMPBackgroundStopResponse(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, 65537))
}

func (s *OMPManagedSession) stopOMPBackgroundJob(ctx context.Context, taskID string) ([]sdk.BackgroundTask, error) {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	return s.stopOMPBackgroundJobWithPoll(ctx, taskID, ticker.C)
}

// stopOMPBackgroundJobWithPoll owns the stop transaction; callers supply the confirmation retry clock.
func (s *OMPManagedSession) stopOMPBackgroundJobWithPoll(ctx context.Context, taskID string, poll <-chan time.Time) ([]sdk.BackgroundTask, error) {
	done := s.idleActivity.begin()
	defer done()
	s.backgroundStopMu.Lock()
	defer s.backgroundStopMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	s.mu.Lock()
	tasks, err := s.ompBackgroundTasksLocked()
	allowed := false
	for _, task := range tasks {
		if task.ID == taskID && task.CanStop {
			allowed = true
			break
		}
	}
	if err == nil && !allowed {
		err = fmt.Errorf("OMP background job has no current structured stop capability: %s", taskID)
	}
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	control := *s.backgroundWork.control
	directory := s.backgroundControlDir
	request := ompBackgroundStopRequest{Version: 1, Generation: control.Generation, SessionID: control.SessionID, JobID: taskID}
	// No mkdir: a closed runtime must never have its extension directory recreated.
	requestPath := filepath.Join(directory, "control-request.json")
	temporary, err := os.CreateTemp(directory, "request-*.json")
	if err == nil {
		request.RequestID = filepath.Base(temporary.Name())
		data, _ := json.Marshal(request)
		_, err = temporary.Write(data)
		closeErr := temporary.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(temporary.Name(), requestPath)
		}
		_ = os.Remove(temporary.Name())
	}
	s.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("send OMP background-job stop: %w", err)
	}
	defer os.Remove(requestPath)
	responsePath := filepath.Join(directory, "control-response.json")
	accepted := false
	for {
		s.mu.Lock()
		c := s.backgroundWork.control
		if s.closed || s.status == "closed" || s.sessionID != request.SessionID || c == nil || c.Generation != request.Generation || c.SessionID != request.SessionID || !s.backgroundWork.valid {
			s.mu.Unlock()
			return nil, fmt.Errorf("OMP background-job session changed")
		}
		tasks, err = s.ompBackgroundTasksLocked()
		gone := true
		for _, job := range s.backgroundWork.jobs {
			if job.ID == taskID {
				gone = false
				break
			}
		}
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if accepted && gone {
			return tasks, nil
		}
		data, readErr := readOMPBackgroundStopResponse(responsePath)
		if readErr == nil {
			var response ompBackgroundStopResponse
			if len(data) > 65536 || json.Unmarshal(data, &response) != nil {
				return nil, fmt.Errorf("invalid OMP background-job stop response")
			}
			if response.RequestID == request.RequestID {
				if response.Version != 1 || response.Generation != request.Generation || response.SessionID != request.SessionID {
					return nil, fmt.Errorf("OMP background-job stop response belongs to another session")
				}
				if !response.Accepted {
					if response.Error != "" {
						return nil, fmt.Errorf("OMP background-job stop: %s", response.Error)
					}
					return nil, fmt.Errorf("OMP background job was not cancelled")
				}
				accepted = true
			}
		} else if !os.IsNotExist(readErr) && !ompTransientResponseReadError(readErr) {
			return nil, fmt.Errorf("read OMP background-job stop: %w", readErr)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("OMP background-job stop confirmation: %w", ctx.Err())
		case <-poll:
		}
	}
}
