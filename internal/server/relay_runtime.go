package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

// Relay lifecycle.
//
// A daemon owns a list of Relay endpoints and attaches to every enabled one at the same time.
// Each endpoint has its own supervisor so one unreachable relay never hides the health of another,
// and applying config starts, stops or retargets only the endpoint that changed.

type RelayEndpointStatus string

const (
	RelayStatusDisabled     RelayEndpointStatus = "disabled"
	RelayStatusReconnecting RelayEndpointStatus = "reconnecting"
	RelayStatusConnected    RelayEndpointStatus = "connected"
	RelayStatusError        RelayEndpointStatus = "error"
)

const (
	relayOverrideEndpointID    = "relay_override"
	relayOverrideEndpointLabel = "Override relay"
)

// RelayEndpointState is one endpoint's configuration plus its live outbound state. The wire
// keeps the flat internalAddress/internalUseTls pair that the app schema expects; diag and
// runtime logic read the single optional dial target.
type RelayEndpointState struct {
	ID             string                 `json:"-"`
	Label          string                 `json:"-"`
	Address        string                 `json:"-"`
	UseTLS         bool                   `json:"-"`
	Internal       *store.RelayDialTarget `json:"-"`
	Enabled        bool                   `json:"-"`
	Status         RelayEndpointStatus    `json:"-"`
	LastError      *string                `json:"-"`
	ConnectedSince *string                `json:"-"`
}

func (s RelayEndpointState) MarshalJSON() ([]byte, error) {
	var internalAddress any
	var internalUseTLS any
	if s.Internal != nil {
		internalAddress = s.Internal.Address
		internalUseTLS = s.Internal.UseTLS
	}
	return json.Marshal(struct {
		ID              string              `json:"id"`
		Label           string              `json:"label"`
		Address         string              `json:"address"`
		UseTLS          bool                `json:"useTls"`
		InternalAddress any                 `json:"internalAddress"`
		InternalUseTLS  any                 `json:"internalUseTls"`
		Enabled         bool                `json:"enabled"`
		Status          RelayEndpointStatus `json:"status"`
		LastError       *string             `json:"lastError"`
		ConnectedSince  *string             `json:"connectedSince"`
	}{
		ID:              s.ID,
		Label:           s.Label,
		Address:         s.Address,
		UseTLS:          s.UseTLS,
		InternalAddress: internalAddress,
		InternalUseTLS:  internalUseTLS,
		Enabled:         s.Enabled,
		Status:          s.Status,
		LastError:       s.LastError,
		ConnectedSince:  s.ConnectedSince,
	})
}

type relayEndpointEntry struct {
	config         store.RelayEndpoint
	status         RelayEndpointStatus
	lastError      *string
	connectedSince *string
	cancel         context.CancelFunc
	running        bool
	dialAddress    string
	dialTLS        bool
}

func (e *relayEndpointEntry) state() RelayEndpointState {
	return RelayEndpointState{
		ID:             e.config.ID,
		Label:          e.config.Label,
		Address:        e.config.Address,
		UseTLS:         e.config.UseTLS,
		Internal:       cloneRelayDialTarget(e.config.Internal),
		Enabled:        e.config.Enabled,
		Status:         e.status,
		LastError:      cloneRelayStringPtr(e.lastError),
		ConnectedSince: cloneRelayStringPtr(e.connectedSince),
	}
}

func cloneRelayDialTarget(target *store.RelayDialTarget) *store.RelayDialTarget {
	if target == nil {
		return nil
	}
	copied := *target
	return &copied
}

func cloneRelayStringPtr(value *string) *string {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

func stringPtr(value string) *string {
	return &value
}

type relayConnectFunc func(ctx context.Context, endpoint store.RelayEndpoint, onConnected func()) error

// relayRuntime owns every endpoint supervisor.
type relayRuntime struct {
	mu      sync.Mutex
	entries map[string]*relayEndpointEntry
	order   []string
	stopped bool
	// wg tracks every supervisor goroutine ever started, including replaced endpoints, so Stop
	// does not return until all of them have exited.
	wg sync.WaitGroup
	// Backoff policy and seams, set once at construction. Instance fields, not globals, so a test
	// can drive one runtime's supervise loop without racing the goroutines other tests leave up.
	stableAfter         time.Duration
	jitter              func(time.Duration) time.Duration
	sleep               func(context.Context, time.Duration) bool
	now                 func() time.Time
	passwordWarningOnce sync.Once
}

func (r *relayRuntime) warnMissingPassword() {
	r.passwordWarningOnce.Do(func() {
		slog.Warn("relay stays off: this host has no daemon password set")
	})
}

func newRelayRuntime() *relayRuntime {
	return &relayRuntime{
		entries:     make(map[string]*relayEndpointEntry),
		stableAfter: relayStableAfter,
		jitter:      relayJitter,
		sleep:       relaySleep,
		now:         time.Now,
	}
}

// Apply reconciles the running supervisors with the desired endpoint list.
//
// Unchanged healthy endpoints keep their live connection; removed, disabled or retargeted ones
// stop; new enabled ones start. Label-only changes update status metadata without reconnecting.
func (r *relayRuntime) Apply(parent context.Context, endpoints []store.RelayEndpoint, connect relayConnectFunc) {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return
	}
	previousEntries := r.entries
	nextEntries := make(map[string]*relayEndpointEntry, len(endpoints))
	nextOrder := make([]string, 0, len(endpoints))
	type pendingStart struct {
		ctx   context.Context
		entry *relayEndpointEntry
	}
	starts := make([]pendingStart, 0, len(endpoints))

	for _, endpoint := range endpoints {
		nextOrder = append(nextOrder, endpoint.ID)
		dialAddress, dialTLS := endpoint.EffectiveRelayDial()
		existing := previousEntries[endpoint.ID]
		reusable := existing != nil &&
			existing.running &&
			existing.config.Enabled &&
			endpoint.Enabled &&
			existing.dialAddress == dialAddress &&
			existing.dialTLS == dialTLS
		if reusable {
			existing.config = endpoint
			nextEntries[endpoint.ID] = existing
			continue
		}
		if existing != nil && existing.cancel != nil {
			existing.cancel()
		}
		entry := &relayEndpointEntry{
			config:      endpoint,
			dialAddress: dialAddress,
			dialTLS:     dialTLS,
		}
		if !endpoint.Enabled {
			entry.status = RelayStatusDisabled
			nextEntries[endpoint.ID] = entry
			continue
		}
		entry.status = RelayStatusReconnecting
		ctx, cancel := context.WithCancel(parent)
		entry.cancel = cancel
		entry.running = true
		nextEntries[endpoint.ID] = entry
		starts = append(starts, pendingStart{ctx: ctx, entry: entry})
	}

	for id, previous := range previousEntries {
		if nextEntries[id] == previous {
			continue
		}
		if previous.cancel != nil {
			previous.cancel()
		}
	}
	r.entries = nextEntries
	r.order = nextOrder
	r.wg.Add(len(starts))
	r.mu.Unlock()

	for _, start := range starts {
		go func(start pendingStart) {
			defer r.wg.Done()
			r.supervise(start.ctx, start.entry, connect)
		}(start)
	}
}

// State returns the configured endpoints in order with their live state.
func (r *relayRuntime) State() []RelayEndpointState {
	r.mu.Lock()
	defer r.mu.Unlock()
	states := make([]RelayEndpointState, 0, len(r.order))
	for _, id := range r.order {
		entry := r.entries[id]
		if entry == nil {
			continue
		}
		states = append(states, entry.state())
	}
	return states
}

func (r *relayRuntime) isCurrentLocked(entry *relayEndpointEntry) bool {
	return !r.stopped && r.entries[entry.config.ID] == entry
}

func (r *relayRuntime) markAttempting(entry *relayEndpointEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.isCurrentLocked(entry) {
		return
	}
	entry.status = RelayStatusReconnecting
	entry.connectedSince = nil
}

func (r *relayRuntime) markConnected(entry *relayEndpointEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.isCurrentLocked(entry) {
		return
	}
	entry.status = RelayStatusConnected
	entry.lastError = nil
	entry.connectedSince = stringPtr(r.now().UTC().Format(time.RFC3339Nano))
}

func (r *relayRuntime) markDisconnected(entry *relayEndpointEntry, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.isCurrentLocked(entry) {
		return
	}
	entry.connectedSince = nil
	if err != nil {
		entry.status = RelayStatusError
		entry.lastError = stringPtr(err.Error())
		return
	}
	entry.status = RelayStatusReconnecting
	entry.lastError = nil
}

// relayStableAfter is how long a connection must live before a later drop is treated as a fresh
// fault. ConnectRelay blocks for the whole life of the connection and returns only when it dies,
// so attempt counts lifetime reconnects, not consecutive failures; the elapsed time is the signal
// that the relay was healthy. A connection that lived this long resets the backoff.
const relayStableAfter = 30 * time.Second

// relayJitter spreads a delay over [d/2, d] (equal jitter) so daemons that dropped together do not
// reconnect in lockstep and hammer the relay as one fleet. relaySleep waits out a delay or stops
// when ctx is cancelled. Both are relayRuntime fields so a test can observe the backoff on one
// runtime without racing the supervise goroutines other tests leave running.
func relayJitter(d time.Duration) time.Duration {
	return d/2 + time.Duration(rand.Int64N(int64(d/2)+1))
}

func relaySleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// supervise keeps one endpoint connected, with linear backoff to 30s. A fixed short retry hammers
// a relay that is down for a while and gives no signal that the outage is long.
func (r *relayRuntime) supervise(ctx context.Context, entry *relayEndpointEntry, connect relayConnectFunc) {
	attempt := 0
	lastErr := ""
	for ctx.Err() == nil {
		r.markAttempting(entry)
		r.mu.Lock()
		if !r.isCurrentLocked(entry) {
			r.mu.Unlock()
			return
		}
		config := entry.config
		r.mu.Unlock()
		start := r.now()
		err := connect(ctx, config, func() {
			if ctx.Err() == nil {
				r.markConnected(entry)
			}
		})
		if ctx.Err() != nil {
			return
		}
		if r.now().Sub(start) >= r.stableAfter {
			attempt = 0
		}
		attempt++
		r.markDisconnected(entry, err)
		if err != nil {
			if message := err.Error(); message != lastErr {
				fmt.Fprintf(os.Stderr, "relay %s (%s) unreachable (attempt %d): %v\n",
					config.Label, entry.dialAddress, attempt, err)
				lastErr = message
			}
		} else {
			lastErr = ""
		}
		delay := time.Duration(attempt) * time.Second
		if delay > 30*time.Second {
			delay = 30 * time.Second
		}
		if !r.sleep(ctx, r.jitter(delay)) {
			return
		}
	}
}

// Stop cancels every endpoint supervisor and waits for all of them to exit. It is safe to call
// repeatedly or concurrently, and Apply is ignored once Stop has run.
func (r *relayRuntime) Stop() {
	r.mu.Lock()
	r.stopped = true
	for _, entry := range r.entries {
		if entry.cancel != nil {
			entry.cancel()
			entry.cancel = nil
		}
		entry.running = false
		entry.status = RelayStatusDisabled
		entry.connectedSince = nil
		entry.lastError = nil
	}
	r.mu.Unlock()
	r.wg.Wait()
}

// ResolveRelayEndpoints reads the endpoint list from a loaded daemon config.
//
// Exported because the CLI has to report where the daemon actually connects:
// reading the file by hand could disagree with the daemon's normalization.
func ResolveRelayEndpoints(cfg map[string]any) ([]store.RelayEndpoint, error) {
	return store.RelayEndpointsFromConfig(cfg)
}

// relayWebSocketURL turns a stored relay address into a dialable WebSocket URL.
func relayWebSocketURL(endpoint string, useTLS bool) string {
	ep := strings.TrimSpace(endpoint)
	if strings.HasPrefix(ep, "ws://") || strings.HasPrefix(ep, "wss://") {
		return ep
	}
	scheme := "ws"
	if useTLS {
		scheme = "wss"
	}
	return scheme + "://" + ep + "/ws"
}

func (s *Server) relayOverrideValue() string {
	s.mu.Lock()
	override := strings.TrimSpace(s.relayOverride)
	s.mu.Unlock()
	if override != "" {
		return override
	}
	return strings.TrimSpace(os.Getenv("BYSPACE_RELAY_ENDPOINT"))
}

// effectiveRelayEndpoints returns the endpoint set the daemon should run right now.
//
// A startup --relay/BYSPACE_RELAY_ENDPOINT override replaces the whole persisted set for this
// launch; the persisted config is never rewritten by an override. Invalid persisted or override
// addresses are returned as errors instead of falling back to a different endpoint.
func (s *Server) effectiveRelayEndpoints() ([]store.RelayEndpoint, error) {
	override := s.relayOverrideValue()
	if override == "" {
		return store.RelayEndpointsFromConfig(s.store.LoadDaemonConfig())
	}
	s.mu.Lock()
	useTLS := s.relayUseTLS
	s.mu.Unlock()
	if envTLS := strings.TrimSpace(os.Getenv("BYSPACE_RELAY_USE_TLS")); envTLS == "true" || envTLS == "1" {
		useTLS = true
	}
	useTLS = useTLS || store.RelayAddressImpliesTLS(override)
	address, resolvedTLS, err := store.NormalizeRelayAddress(override, &useTLS)
	if err != nil {
		return nil, fmt.Errorf("invalid relay override %q: %w", override, err)
	}
	return []store.RelayEndpoint{{
		ID:      relayOverrideEndpointID,
		Label:   relayOverrideEndpointLabel,
		Address: address,
		UseTLS:  resolvedTLS,
		Enabled: true,
	}}, nil
}

// ApplyRelayConfig reconciles outbound relay connections with the stored config.
//
// Called at boot and after every config write, so enabling, disabling, editing or removing a
// relay endpoint updates connections live without restarting the daemon.
func (s *Server) ApplyRelayConfig(ctx context.Context) {
	if s.relay == nil {
		return
	}
	endpoints, err := s.effectiveRelayEndpoints()
	if err != nil {
		slog.Error("relay configuration rejected", "error", err)
		return
	}
	if store.HasEnabledRelayEndpoint(endpoints) && s.daemonPasswordHash() == "" {
		// Dialling anyway opens sockets this daemon then refuses at the first frame. Keep them off
		// and say so once, clearly.
		s.relay.warnMissingPassword()
		blocked := make([]store.RelayEndpoint, len(endpoints))
		for i, endpoint := range endpoints {
			endpoint.Enabled = false
			blocked[i] = endpoint
		}
		endpoints = blocked
	}
	parent := s.bgCtx
	if parent == nil {
		parent = ctx
	}
	s.relay.Apply(parent, endpoints, func(ctx context.Context, endpoint store.RelayEndpoint, onConnected func()) error {
		address, useTLS := endpoint.EffectiveRelayDial()
		return s.connectRelay(ctx, relayWebSocketURL(address, useTLS), onConnected)
	})
}

// relayRuntimeEndpointStates is the daemon status RPC's endpoint list.
func (s *Server) relayRuntimeEndpointStates() []RelayEndpointState {
	if s.relay == nil {
		return []RelayEndpointState{}
	}
	return s.relay.State()
}

type RelayRuntimeState struct {
	Enabled   bool                 `json:"enabled"`
	Connected bool                 `json:"connected"`
	Endpoints []RelayEndpointState `json:"endpoints"`
}

// relayRuntimeState is the live relay picture /health reports and `daemon status` prints.
func (s *Server) relayRuntimeState() RelayRuntimeState {
	if s.relay == nil {
		return RelayRuntimeState{Endpoints: []RelayEndpointState{}}
	}
	states := s.relay.State()
	enabled := false
	connected := false
	for _, state := range states {
		if state.Enabled {
			enabled = true
		}
		if state.Status == RelayStatusConnected {
			connected = true
		}
	}
	return RelayRuntimeState{Enabled: enabled, Connected: connected, Endpoints: states}
}
