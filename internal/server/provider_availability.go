package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

const providerAvailabilityTTL = time.Minute
const providerAvailabilityErrorTTL = 10 * time.Second
const providerAvailabilityTimeout = 5 * time.Second

type providerAvailability struct {
	Provider  string `json:"provider"`
	Available bool   `json:"available"`
	Error     any    `json:"error"`
}
type availabilityFlight struct {
	identity string
	done     chan struct{}
	cancel   context.CancelFunc
	result   providerAvailability
	expires  time.Time
	finished bool
}

// Availability is separate from the model catalog: a read must never discover
// models, inherit its last-good fallback, or run a disabled provider.
type providerAvailabilityState struct {
	mu          sync.Mutex
	entries     map[string]*availabilityFlight
	generation  uint64
	generations map[string]uint64
	closed      bool
	wg          sync.WaitGroup
	now         func() time.Time
	timeout     time.Duration
	joined      func()
}

func (s *Server) listProviderAvailability(ctx context.Context) []providerAvailability {
	state := &s.providerAvailability
	state.mu.Lock()
	config := providersFromConfig(s.store.LoadDaemonConfig())
	generation := state.generation
	versions := make(map[string]uint64, len(state.generations))
	for id, version := range state.generations {
		versions[id] = version
	}
	state.mu.Unlock()
	ids := providers.ServedProviderIDs()
	for id := range config {
		ids[id] = true
	}
	ordered := make([]string, 0, len(ids))
	for id := range ids {
		ordered = append(ordered, id)
	}
	sort.Strings(ordered)
	rows := make([]providerAvailability, len(ordered))
	var wg sync.WaitGroup
	for index, id := range ordered {
		wg.Add(1)
		go func(index int, id string) {
			defer wg.Done()
			rows[index] = s.getProviderAvailability(ctx, id, config, generation, versions[id])
		}(index, id)
	}
	wg.Wait()
	return rows
}

func (s *Server) getProviderAvailability(ctx context.Context, id string, config map[string]any, generation, providerGeneration uint64) providerAvailability {
	unavailable := func(err error) providerAvailability { return providerAvailability{Provider: id, Error: err.Error()} }
	cfg, _ := config[id].(map[string]any)
	if enabled, ok := cfg["enabled"].(bool); ok && !enabled {
		return unavailable(fmt.Errorf("provider %s is disabled", id))
	}
	launch := providers.LaunchConfig{Provider: id, ProviderConfig: cfg, Env: os.Environ()}
	if id == "pi" && providers.ResolveProviderSpecWithConfig(id, cfg).Protocol == "pi-rpc" {
		launch.CommandOverride = s.piCommand
	}
	env, _ := cfg["env"].(map[string]any)
	for key, value := range env {
		if text, ok := value.(string); ok {
			launch.Env = setEnv(launch.Env, key, text)
		}
	}
	spec, command, argv, err := providers.ProviderCommandForLaunch(launch)
	if err != nil {
		return unavailable(err)
	}
	encoded, _ := json.Marshal([]any{spec.Protocol, command, argv, cfg, providerBinaryIdentity(command)})
	identity := string(encoded)
	state := &s.providerAvailability
	state.mu.Lock()
	if state.closed || generation != state.generation || providerGeneration != state.generations[id] {
		state.mu.Unlock()
		return unavailable(fmt.Errorf("provider availability invalidated"))
	}
	now := time.Now
	if state.now != nil {
		now = state.now
	}
	flight := state.entries[id]
	if flight != nil && flight.identity == identity && (!flight.finished || now().Before(flight.expires)) {
		joined := state.joined
		pending := !flight.finished
		state.mu.Unlock()
		if joined != nil && pending {
			joined()
		}
		return waitProviderAvailability(ctx, id, flight)
	}
	if flight != nil {
		flight.cancel()
	}
	timeout := state.timeout
	if timeout == 0 {
		timeout = providerAvailabilityTimeout
	}
	probeCtx, cancel := context.WithTimeout(s.backgroundContext(), timeout)
	flight = &availabilityFlight{identity: identity, done: make(chan struct{}), cancel: cancel}
	if state.entries == nil {
		state.entries = make(map[string]*availabilityFlight)
	}
	state.entries[id] = flight
	state.wg.Add(1)
	state.mu.Unlock()
	go func() {
		defer state.wg.Done()
		defer cancel()
		result := providerAvailability{Provider: id}
		err := providers.CheckLaunchAvailability(probeCtx, launch)
		ttl := providerAvailabilityTTL
		if err != nil {
			result.Error = err.Error()
			ttl = providerAvailabilityErrorTTL
		} else {
			result.Available = true
		}
		state.mu.Lock()
		if state.closed || generation != state.generation || providerGeneration != state.generations[id] || state.entries[id] != flight {
			result = unavailable(fmt.Errorf("provider availability invalidated"))
		}
		flight.result = result
		flight.expires = now().Add(ttl)
		flight.finished = true
		close(flight.done)
		state.mu.Unlock()
	}()
	return waitProviderAvailability(ctx, id, flight)
}

func waitProviderAvailability(ctx context.Context, id string, flight *availabilityFlight) providerAvailability {
	select {
	case <-ctx.Done():
		return providerAvailability{Provider: id, Error: ctx.Err().Error()}
	case <-flight.done:
		return flight.result
	}
}

func (s *Server) invalidateProviderAvailability(ids []string) {
	state := &s.providerAvailability
	state.mu.Lock()
	defer state.mu.Unlock()
	if len(ids) == 0 {
		state.generation++
		for _, flight := range state.entries {
			flight.cancel()
		}
		state.entries = nil
		return
	}
	if state.generations == nil {
		state.generations = make(map[string]uint64)
	}
	for _, id := range ids {
		state.generations[id]++
		if flight := state.entries[id]; flight != nil {
			flight.cancel()
			delete(state.entries, id)
		}
	}
}

func (s *Server) closeProviderAvailability() {
	state := &s.providerAvailability
	state.mu.Lock()
	state.closed = true
	for _, flight := range state.entries {
		flight.cancel()
	}
	state.mu.Unlock()
	state.wg.Wait()
}
