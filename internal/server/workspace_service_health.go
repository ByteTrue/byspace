package server

import (
	"maps"
	"time"

	"github.com/ByteTrue/byspace/internal/workspace"
)

// Watch the exact PTY launch. A successful TCP connection means the local
// service is usable, independently of any public exposure.
func (s *Server) watchWorkspaceService(entry *workspaceScript) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	failures := 0
	for {
		select {
		case <-entry.sess.Exited():
			return
		case <-s.pollStop:
			<-entry.sess.Exited()
			return
		case <-ticker.C:
			s.mu.Lock()
			current := entry.Status == "running" && !entry.stopRequested
			s.mu.Unlock()
			if !current {
				continue
			}

			health := ""
			switch {
			case !s.serviceConfigurationCurrent(entry):
				failures = 0
			case isPortOpen(entry.Port):
				health = "healthy"
				failures = 0
			default:
				failures++
				if failures < 2 {
					continue
				}
				health = "unhealthy"
			}
			s.mu.Lock()
			changed := entry.Status == "running" && !entry.stopRequested && entry.Health != health
			select {
			case <-entry.sess.Exited():
				changed = false
			default:
			}
			if changed {
				entry.Health = health
			}
			s.mu.Unlock()
			if changed {
				s.broadcastScriptStatus(entry.WorkspaceID)
			}
		}
	}
}

func (s *Server) serviceConfigurationCurrent(entry *workspaceScript) bool {
	if !maps.Equal(serviceConfigs(workspace.ReadScriptConfigs(entry.Cwd)), entry.Services) {
		return false
	}
	cwd, _, err := s.automationTarget(entry.WorkspaceID)
	return err == nil && cwd == entry.Cwd
}
