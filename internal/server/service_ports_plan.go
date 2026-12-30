package server

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"

	"github.com/ByteTrue/byspace/internal/workspace"
)

// A plan holds reservations for declared peers that have yet to start. Once a
// peer launches, the existing per-launch owner takes its reservation.
type workspaceServicePlan struct {
	mu    sync.Mutex
	ports map[string]*workspaceScript // guarded by Server.mu
}

func serviceConfigs(configs map[string]workspace.ScriptConfig) map[string]workspace.ScriptConfig {
	services := make(map[string]workspace.ScriptConfig)
	for name, config := range configs {
		if config.IsService() {
			services[name] = config
		}
	}
	return services
}

func (s *Server) planServiceLaunch(ctx context.Context, cwd string, entry *workspaceScript, configs map[string]workspace.ScriptConfig) (map[string]string, error) {
	id := entry.WorkspaceID
	names := make([]string, 0, len(configs))
	for name := range configs {
		names = append(names, name)
	}
	if err := workspace.AssertNoServiceEnvNameCollisions(names); err != nil {
		return nil, err
	}
	sort.Strings(names)

	s.mu.Lock()
	plan := s.servicePlans[id]
	if plan == nil {
		plan = &workspaceServicePlan{ports: make(map[string]*workspaceScript)}
		if s.servicePlans == nil {
			s.servicePlans = make(map[string]*workspaceServicePlan)
		}
		s.servicePlans[id] = plan
	}
	s.mu.Unlock()
	plan.mu.Lock()
	defer plan.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	for _, active := range s.workspaceScripts {
		if active != entry && active.WorkspaceID == id && active.IsService &&
			(active.Status == "running" || (active.Status == "starting" && active.Port > 0)) &&
			(active.Cwd != cwd || !maps.Equal(active.Services, configs)) {
			s.mu.Unlock()
			return nil, fmt.Errorf("stop workspace service %q before starting with the changed service plan", active.Name)
		}
	}
	for name, peer := range plan.ports {
		if config, ok := configs[name]; !ok || config != peer.Config || peer.Cwd != cwd {
			s.scriptPorts.release(peer, peer.Port)
			delete(plan.ports, name)
		}
	}
	s.mu.Unlock()

	peers := make([]workspace.ServicePeer, 0, len(names))
	for _, name := range names {
		port, err := s.planServicePort(ctx, cwd, plan, entry, name, configs[name])
		if err != nil {
			return nil, err
		}
		peers = append(peers, workspace.ServicePeer{ScriptName: name, Port: port})
	}
	if !maps.Equal(configs, serviceConfigs(workspace.ReadScriptConfigs(cwd))) {
		return nil, fmt.Errorf("workspace services changed during launch; retry")
	}
	return workspace.BuildServiceEnv(entry.Name, s.listenAddr, peers)
}

func (s *Server) planServicePort(ctx context.Context, cwd string, plan *workspaceServicePlan, entry *workspaceScript, name string, config workspace.ScriptConfig) (int, error) {
	id := entry.WorkspaceID
	s.mu.Lock()
	current := s.workspaceScripts[s.scriptKey(id, name)]
	if current != nil && current.Port > 0 && (current.Status == "running" || current.Status == "starting") {
		port := current.Port
		valid := !current.stopRequested && current.Cwd == cwd && current.Config == config
		s.mu.Unlock()
		if !valid {
			return 0, fmt.Errorf("stop workspace service %q before starting with the changed service plan", name)
		}
		return port, nil
	}
	if peer := plan.ports[name]; peer != nil {
		port := peer.Port
		if name == entry.Name {
			if !s.scriptPorts.transfer(peer, entry, port) {
				s.mu.Unlock()
				return 0, fmt.Errorf("workspace service %q lost its port reservation; retry", name)
			}
			entry.Port = port
			delete(plan.ports, name)
		}
		s.mu.Unlock()
		return port, nil
	}

	preferred := 0
	if current != nil {
		preferred = current.Port
	}
	if name == entry.Name {
		preferred = entry.PreferredPort
	}
	s.mu.Unlock()

	target, _, err := s.automationTarget(id)
	if err != nil {
		return 0, err
	}
	if target != cwd || workspace.ReadScriptConfigs(cwd)[name] != config {
		return 0, fmt.Errorf("workspace service %q changed during port allocation; retry", name)
	}
	owner := entry
	if name != entry.Name {
		owner = &workspaceScript{WorkspaceID: id, Cwd: cwd, Name: name, Config: config}
	}
	port, err := s.allocateServicePort(ctx, cwd, owner, config, preferred)
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	owner.Port = port
	if owner != entry {
		plan.ports[name] = owner
	}
	s.mu.Unlock()
	return port, nil
}

func (s *Server) allocateServicePort(ctx context.Context, cwd string, owner *workspaceScript, config workspace.ScriptConfig, preferred int) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	switch {
	case strings.TrimSpace(config.PortScript) != "":
		branch, _ := workspace.BranchName(ctx, cwd)
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		// Wait for the bounded allocator before releasing ownership. Canceling
		// only its shell can strand a descendant on Unix.
		port, err := AllocatePortFromScript(context.WithoutCancel(ctx), config.PortScript, cwd, owner.Name, owner.WorkspaceID, branch)
		if cancelErr := ctx.Err(); cancelErr != nil {
			return 0, cancelErr
		}
		if err != nil {
			return 0, err
		}
		// A project allocator is allowed to return an external listener.
		if !s.scriptPorts.reserve(owner, port) {
			return 0, fmt.Errorf("port %d is already assigned to another script", port)
		}
		return port, nil
	case strings.TrimSpace(config.PortRange) != "":
		window, err := ParsePortRange(config.PortRange)
		if err != nil {
			return 0, err
		}
		return s.scriptPorts.AllocateFromRange(owner, window, preferred)
	default:
		return s.scriptPorts.Allocate(owner, config.Port, preferred)
	}
}

// A running peer already has this address in its environment. Keep the
// reservation available to the stopped service until the last peer exits.
func (s *Server) retireServicePortLocked(entry *workspaceScript) {
	if entry.Port == 0 {
		return
	}
	plan := s.servicePlans[entry.WorkspaceID]
	if plan != nil {
		for _, peer := range s.workspaceScripts {
			if peer != entry && peer.WorkspaceID == entry.WorkspaceID && peer.IsService &&
				(peer.Status == "running" || peer.Status == "starting") && maps.Equal(peer.Services, entry.Services) {
				planned := &workspaceScript{WorkspaceID: entry.WorkspaceID, Cwd: entry.Cwd, Name: entry.Name, Port: entry.Port, Config: entry.Config}
				if s.scriptPorts.transfer(entry, planned, entry.Port) {
					plan.ports[entry.Name] = planned
					return
				}
				break
			}
		}
	}
	s.scriptPorts.release(entry, entry.Port)
}

// A plan never keeps unused reservations after the last launch has ended.
func (s *Server) releaseIdleServicePlanLocked(workspaceID string) {
	plan := s.servicePlans[workspaceID]
	if plan == nil {
		return
	}
	for _, entry := range s.workspaceScripts {
		if entry.WorkspaceID == workspaceID && entry.IsService &&
			(entry.Status == "starting" || entry.Status == "running" || entry.stopping != nil) {
			return
		}
	}
	for _, peer := range plan.ports {
		s.scriptPorts.release(peer, peer.Port)
	}
	delete(s.servicePlans, workspaceID)
}
