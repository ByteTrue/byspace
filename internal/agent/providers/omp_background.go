package providers

import (
	"context"
	"fmt"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// ManageBackgroundTerminal presents the native roster without weakening the idle-safety
// snapshot. Unknown job kinds remain visible. OMP's /jobs kill prompt route is not a
// structured control API: until one is negotiated these jobs are deliberately read-only.
func (s *OMPManagedSession) ManageBackgroundTerminal(ctx context.Context, taskID string) ([]sdk.BackgroundTask, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, fmt.Errorf("OMP session is closed")
	}
	if taskID != "" {
		return nil, fmt.Errorf("this OMP runtime has no structured background-job stop capability")
	}
	if !s.backgroundWork.observed {
		return nil, nil
	}
	if !s.backgroundWork.valid {
		return nil, fmt.Errorf("OMP background-job inventory is invalid")
	}
	tasks := make([]sdk.BackgroundTask, 0, len(s.backgroundWork.jobs))
	for _, job := range s.backgroundWork.jobs {
		// Native subagents already have their own track; they still veto collection.
		if job.Type == "task" {
			continue
		}
		kind := job.Type
		if kind == "bash" {
			kind = "shell"
		}
		description := job.Intent
		if description == "" {
			description = job.Label
		}
		tasks = append(tasks, sdk.BackgroundTask{ID: job.ID, Kind: kind, Command: job.Command, Description: optionalBackgroundString(description), Status: "running", NativeSessionID: s.sessionID})
	}
	return tasks, nil
}
