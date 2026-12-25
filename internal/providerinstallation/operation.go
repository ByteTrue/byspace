package providerinstallation

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

type Operation struct {
	ID           string `json:"id"`
	RestartScope string `json:"restartScope"`
	Status       string `json:"status"`
	Output       string `json:"output"`
	Truncated    bool   `json:"truncated"`
	Message      string `json:"message"`
	StartedAt    string `json:"startedAt"`
	FinishedAt   string `json:"finishedAt"`
}
type runningUpdate struct {
	operation Operation
	cancel    context.CancelFunc
	identity  string
	output    outputSanitizer
}

// Update starts only the allowlisted native updater of the saved launch. An open
// Settings view does not own this process; closing or reconnecting keeps it running.
func (s *Service) Update(id string) (*Operation, error) {
	launch, _, err := s.resolve(id)
	if err != nil {
		return nil, err
	}
	policy, ok := policies[launch.Kind]
	if !ok || len(policy.args) == 0 || launch.External {
		return nil, errors.New("provider has no supported native updater")
	}
	identity := launchIdentity(id, launch)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("provider installations are closed")
	}
	if current := s.updates[id]; current != nil && current.operation.Status == "running" {
		if current.identity != identity {
			return nil, errors.New("the previous provider launch is still updating")
		}
		return copyOperation(current), nil
	}
	s.sequence++
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Minute)
	scope := "new_agents"
	if launch.Kind == "opencode" {
		scope = "opencode_server"
	}
	current := &runningUpdate{
		operation: Operation{
			ID:     fmt.Sprintf("%d-%d", s.options.Now().UnixNano(), s.sequence),
			Status: "running", RestartScope: scope, StartedAt: s.options.Now().UTC().Format(time.RFC3339Nano),
		},
		cancel: cancel, identity: identity,
	}
	s.updates[id] = current
	s.wg.Add(1)
	go s.runUpdate(ctx, id, launch, policy.args, current)
	return copyOperation(current), nil
}
func copyOperation(current *runningUpdate) *Operation {
	if current == nil {
		return nil
	}
	snapshot := current.operation
	return &snapshot
}
func (s *Service) Snapshot(id string) *Operation {
	launch, _, err := s.resolve(id)
	if err != nil {
		return nil
	}
	identity := launchIdentity(id, launch)
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.updates[id]
	if current == nil || current.identity != identity {
		return nil
	}
	return copyOperation(current)
}
func (s *Service) Cancel(id, operationID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.updates[id]
	if current == nil || current.operation.ID != operationID {
		return errors.New("update operation does not exist")
	}
	if current.operation.Status == "running" {
		current.cancel()
	}
	return nil
}

type progressWriter struct {
	service *Service
	current *runningUpdate
}

func (w progressWriter) Write(p []byte) (int, error) {
	s := w.service
	s.mu.Lock()
	defer s.mu.Unlock()
	op := &w.current.operation
	op.Output += w.current.output.append(p)
	var truncated bool
	op.Output, truncated = outputTail(op.Output, s.options.OutputLimit)
	op.Truncated = op.Truncated || truncated
	return len(p), nil
}

// A standalone Codex updater identifies its install through CODEX_HOME, not
// the account-specific home of the agent that will use it. Resolve symlinks and
// Windows short names so the derived installation root matches the actual install.
func codexUpdateLaunch(launch Launch) Launch {
	executable, err := filepath.EvalSymlinks(launch.Command)
	if err != nil {
		executable = launch.Command
	}
	segment := string(filepath.Separator) + filepath.Join("packages", "standalone") + string(filepath.Separator)
	index := strings.LastIndex(executable, segment)
	if index <= 0 {
		return launch
	}
	env := make([]string, 0, len(launch.Env)+1)
	for _, entry := range launch.Env {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(key, "CODEX_HOME") {
			env = append(env, entry)
		}
	}
	launch.Env = append(env, "CODEX_HOME="+executable[:index])
	return launch
}

func (s *Service) runUpdate(ctx context.Context, id string, launch Launch, args []string, current *runningUpdate) {
	defer s.wg.Done()
	defer current.cancel()
	if launch.Kind == "codex" {
		launch = codexUpdateLaunch(launch)
	}
	cmd := command(ctx, launch, args)
	writer := progressWriter{s, current}
	cmd.Stdout = writer
	cmd.Stderr = writer
	err := cmd.Run()
	s.mu.Lock()
	op := &current.operation
	op.Status = "succeeded"
	if err != nil {
		op.Status = "failed"
		op.Message = err.Error()
	}
	if ctx.Err() != nil {
		op.Status = "cancelled"
		op.Message = ctx.Err().Error()
	}
	if op.Status == "succeeded" {
		for key := range s.inspections {
			if strings.HasPrefix(key, current.identity) {
				delete(s.inspections, key)
			}
		}
		for key := range s.checks {
			delete(s.checks, key)
		}
	}
	op.FinishedAt = s.options.Now().UTC().Format(time.RFC3339Nano)
	succeeded := op.Status == "succeeded"
	s.mu.Unlock()
	if succeeded && s.options.OnUpdated != nil {
		s.options.OnUpdated(id)
	}
}
