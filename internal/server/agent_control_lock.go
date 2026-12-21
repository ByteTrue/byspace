package server

import "fmt"

// Live controls hold this lock across native acknowledgement and persistence.
// A switch waits for already-running controls, while controls that captured a
// retired runtime fail instead of writing the source record over the target.
func (s *Server) lockAgentControls(mp *managedPi, expected string) error {
	mp.controlMu.Lock()
	s.mu.Lock()
	rec := mp.recordSnapshot()
	current := s.agents[rec.ID] == mp && !mp.closing.Load() && (expected == "" || rec.Provider == expected)
	s.mu.Unlock()
	if !current {
		mp.controlMu.Unlock()
		return fmt.Errorf("agent runtime changed; retry the control request")
	}
	return nil
}
