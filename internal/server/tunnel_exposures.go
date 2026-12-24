package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type tunnelExposureHandle interface {
	Close() error
}

type tunnelExposureProviderEvents struct {
	OnEvent       func(state, url, stability, detail, errText string)
	OnClosed      func(errText string)
	OnCloseFailed func(errText string)
}

type tunnelExposureProvider interface {
	ID() string
	PluginID() string
	Label() string
	Description() string
	DocsURL() string
	Status(ctx context.Context) map[string]any
	Open(ctx context.Context, exposureID string, target map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error)
}

type tunnelExposureCloseJob struct {
	done   chan struct{}
	closed bool
	err    error
}

type tunnelExposureRecord struct {
	ID          string
	ProviderID  string
	Target      map[string]any
	State       string
	URL         *string
	Stability   *string
	Detail      *string
	Error       *string
	CreatedAt   string
	UpdatedAt   string
	Handle      tunnelExposureHandle
	closing     bool
	closeFailed bool
}

type tunnelManagerEvent struct {
	Kind       string
	ExposureID string
	Error      string
	Exposure   map[string]any
}

type tunnelExposureManager struct {
	mu             sync.Mutex
	providers      map[string]tunnelExposureProvider
	exposures      map[string]*tunnelExposureRecord
	closeJobs      map[string]*tunnelExposureCloseJob
	listeners      []func()
	eventListeners map[int]func(tunnelManagerEvent)
	nextEventSubID int

	transitionMu sync.Mutex

	eventMu     sync.Mutex
	eventQueue  []tunnelManagerEvent
	eventWake   chan struct{}
	notifyMu    sync.Mutex
	notifyQueue []func()
	notifyWake  chan struct{}
	stopCh      chan struct{}
	stopOnce    sync.Once
}

func newTunnelExposureManager() *tunnelExposureManager {
	m := &tunnelExposureManager{
		providers:      make(map[string]tunnelExposureProvider),
		exposures:      make(map[string]*tunnelExposureRecord),
		closeJobs:      make(map[string]*tunnelExposureCloseJob),
		eventListeners: map[int]func(tunnelManagerEvent){},
		eventWake:      make(chan struct{}, 1),
		notifyWake:     make(chan struct{}, 1),
		stopCh:         make(chan struct{}),
	}
	go m.runEventLoop()
	go m.runNotifyLoop()
	return m
}

func (m *tunnelExposureManager) stopDelivery() {
	m.stopOnce.Do(func() { close(m.stopCh) })
}

func (m *tunnelExposureManager) runEventLoop() {
	for {
		select {
		case <-m.stopCh:
			return
		case <-m.eventWake:
			for {
				m.eventMu.Lock()
				if len(m.eventQueue) == 0 {
					m.eventMu.Unlock()
					break
				}
				event := m.eventQueue[0]
				m.eventQueue = m.eventQueue[1:]
				m.eventMu.Unlock()
				m.mu.Lock()
				listeners := make([]func(tunnelManagerEvent), 0, len(m.eventListeners))
				for _, listener := range m.eventListeners {
					listeners = append(listeners, listener)
				}
				m.mu.Unlock()
				for _, listener := range listeners {
					listener(event)
				}
			}
		}
	}
}

func (m *tunnelExposureManager) runNotifyLoop() {
	for {
		select {
		case <-m.stopCh:
			return
		case <-m.notifyWake:
			for {
				m.notifyMu.Lock()
				if len(m.notifyQueue) == 0 {
					m.notifyMu.Unlock()
					break
				}
				listener := m.notifyQueue[0]
				m.notifyQueue = m.notifyQueue[1:]
				m.notifyMu.Unlock()
				listener()
			}
		}
	}
}

func (m *tunnelExposureManager) registerProvider(provider tunnelExposureProvider) error {
	m.mu.Lock()
	id := strings.TrimSpace(provider.ID())
	if id == "" {
		m.mu.Unlock()
		return newHostError("invalid_target", "Tunnel provider ID is required")
	}
	if _, exists := m.providers[id]; exists {
		m.mu.Unlock()
		return newHostError("provider_duplicate", fmt.Sprintf("Tunnel provider %q is already registered", id))
	}
	m.providers[id] = provider
	m.mu.Unlock()
	m.notifyChanged()
	m.emitEvent(tunnelManagerEvent{Kind: "providers.changed"})
	return nil
}

func (m *tunnelExposureManager) unregisterProvider(providerID string) {
	id := strings.TrimSpace(providerID)
	m.mu.Lock()
	delete(m.providers, id)
	var owned []string
	for exposureID, record := range m.exposures {
		if record != nil && record.ProviderID == id {
			owned = append(owned, exposureID)
		}
	}
	m.mu.Unlock()
	for _, exposureID := range owned {
		m.closeExposure(context.Background(), exposureID)
	}
	m.emitEvent(tunnelManagerEvent{Kind: "providers.changed"})
}

func (m *tunnelExposureManager) openAndWait(ctx context.Context, input struct {
	providerID string
	host       string
	port       int
	id         string
	label      string
	slug       string
}, timeout time.Duration) (map[string]any, *hostError) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	exposure, err := m.open(ctx, input)
	if err != nil {
		return nil, err
	}
	exposureID := strings.TrimSpace(input.id)
	if exposureID == "" {
		exposureID, _ = exposure["id"].(string)
	}
	deadline := time.Now().Add(timeout)
	for {
		current := m.getExposure(exposureID)
		if current == nil {
			m.closeExposure(context.Background(), exposureID)
			return nil, newHostError("aborted", "Tunnel exposure was closed while opening")
		}
		state, _ := current["state"].(string)
		switch state {
		case "ready":
			return current, nil
		case "error":
			message, _ := current["error"].(string)
			if message == "" {
				message = "Tunnel provider failed to open"
			}
			if _, closeErr := m.closeExposure(context.Background(), exposureID); closeErr != nil {
				message = fmt.Sprintf("%s; could not close tunnel: %v", message, closeErr)
			}
			return nil, newHostError("open_failed", message)
		}
		if ctx.Err() != nil {
			m.closeExposure(context.Background(), exposureID)
			return nil, newHostError("aborted", "Tunnel exposure request was aborted")
		}
		if time.Now().After(deadline) {
			m.closeExposure(context.Background(), exposureID)
			return nil, newHostError("open_timeout", "Timed out waiting for tunnel provider to become ready")
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (m *tunnelExposureManager) subscribe(listener func(tunnelManagerEvent)) func() {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.nextEventSubID
	m.nextEventSubID++
	m.eventListeners[id] = listener
	return func() {
		m.mu.Lock()
		delete(m.eventListeners, id)
		m.mu.Unlock()
	}
}

func (m *tunnelExposureManager) emitEvent(event tunnelManagerEvent) {
	m.eventMu.Lock()
	m.eventQueue = append(m.eventQueue, event)
	m.eventMu.Unlock()
	select {
	case m.eventWake <- struct{}{}:
	default:
	}
}

func (m *tunnelExposureManager) notifyChanged() {
	m.mu.Lock()
	listeners := append([]func(){}, m.listeners...)
	m.mu.Unlock()
	if len(listeners) == 0 {
		return
	}
	m.notifyMu.Lock()
	m.notifyQueue = append(m.notifyQueue, listeners...)
	m.notifyMu.Unlock()
	select {
	case m.notifyWake <- struct{}{}:
	default:
	}
}

func (m *tunnelExposureManager) enqueueListeners(listeners []func()) {
	if len(listeners) == 0 {
		return
	}
	m.notifyMu.Lock()
	m.notifyQueue = append(m.notifyQueue, listeners...)
	m.notifyMu.Unlock()
	select {
	case m.notifyWake <- struct{}{}:
	default:
	}
}

func (m *tunnelExposureManager) addListener(listener func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listeners = append(m.listeners, listener)
}

func tunnelNullableString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func (m *tunnelExposureManager) snapshotLocked(record *tunnelExposureRecord) map[string]any {
	target := map[string]any{"host": record.Target["host"], "port": record.Target["port"]}
	if label, ok := record.Target["label"]; ok {
		target["label"] = label
	}
	if slug, ok := record.Target["slug"]; ok {
		target["slug"] = slug
	}
	return map[string]any{
		"id": record.ID, "providerId": record.ProviderID, "target": target,
		"state": record.State, "url": tunnelNullableString(record.URL),
		"stability": tunnelNullableString(record.Stability),
		"detail":    tunnelNullableString(record.Detail), "error": tunnelNullableString(record.Error),
		"createdAt": record.CreatedAt, "updatedAt": record.UpdatedAt,
	}
}

func (m *tunnelExposureManager) listProviders(ctx context.Context) []map[string]any {
	m.mu.Lock()
	providers := make([]tunnelExposureProvider, 0, len(m.providers))
	for _, provider := range m.providers {
		providers = append(providers, provider)
	}
	m.mu.Unlock()
	sort.SliceStable(providers, func(i, j int) bool { return providers[i].ID() < providers[j].ID() })
	out := make([]map[string]any, 0, len(providers))
	for _, provider := range providers {
		var status map[string]any
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					status = map[string]any{"status": "unavailable", "reason": fmt.Sprint(recovered)}
				}
			}()
			status = provider.Status(ctx)
		}()
		if status == nil {
			status = map[string]any{"status": "unavailable", "reason": "Provider status unavailable"}
		}
		info := map[string]any{
			"id": provider.ID(), "pluginId": provider.PluginID(), "label": provider.Label(),
			"availability": status,
		}
		if description := provider.Description(); description != "" {
			info["description"] = description
		}
		if docs := provider.DocsURL(); docs != "" {
			info["docsUrl"] = docs
		}
		out = append(out, info)
	}
	return out
}

func (m *tunnelExposureManager) listExposures() []map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]map[string]any, 0, len(m.exposures))
	for _, record := range m.exposures {
		out = append(out, m.snapshotLocked(record))
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i]["createdAt"].(string) < out[j]["createdAt"].(string)
	})
	return out
}

var tunnelHostnamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*\.?$`)

func isValidTunnelTargetHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if strings.ContainsAny(host, " \t\r\n/\\?#@") {
		return false
	}
	bracketed := strings.HasPrefix(host, "[") || strings.HasSuffix(host, "]")
	if bracketed {
		if !strings.HasPrefix(host, "[") || !strings.HasSuffix(host, "]") {
			return false
		}
		ip := net.ParseIP(host[1 : len(host)-1])
		return ip != nil && ip.To4() == nil
	}
	if ip := net.ParseIP(host); ip != nil {
		return true
	}
	if strings.Contains(host, ":") {
		return false
	}
	return tunnelHostnamePattern.MatchString(strings.ToLower(host))
}

func (m *tunnelExposureManager) open(ctx context.Context, input struct {
	providerID string
	host       string
	port       int
	id         string
	label      string
	slug       string
}) (map[string]any, *hostError) {
	host := strings.TrimSpace(input.host)
	if !isValidTunnelTargetHost(host) || input.port < 1 || input.port > 65535 {
		return nil, newHostError("invalid_target", "Invalid tunnel target host or port")
	}
	if input.id != "" && len(input.id) > 256 {
		return nil, newHostError("invalid_target", "Tunnel exposure ID is too long")
	}
	m.mu.Lock()
	provider := m.providers[strings.TrimSpace(input.providerID)]
	if provider == nil {
		m.mu.Unlock()
		return nil, newHostError("provider_not_found", fmt.Sprintf("Tunnel provider %q is not found", input.providerID))
	}
	exposureID := strings.TrimSpace(input.id)
	if exposureID == "" {
		exposureID = "exp_" + randomHex(8)
	}
	if _, exists := m.exposures[exposureID]; exists {
		m.mu.Unlock()
		return nil, newHostError("exposure_duplicate", fmt.Sprintf("Tunnel exposure %q already exists", exposureID))
	}
	now := formatHostTime(time.Now())
	target := map[string]any{"host": host, "port": input.port}
	if strings.TrimSpace(input.label) != "" {
		target["label"] = strings.TrimSpace(input.label)
	}
	if strings.TrimSpace(input.slug) != "" {
		target["slug"] = strings.TrimSpace(input.slug)
	}
	record := &tunnelExposureRecord{
		ID: exposureID, ProviderID: provider.ID(), Target: target,
		State: "connecting", CreatedAt: now, UpdatedAt: now,
	}
	m.exposures[exposureID] = record
	initialSnapshot := m.snapshotLocked(record)
	m.mu.Unlock()
	m.emitEvent(tunnelManagerEvent{Kind: "exposure.changed", ExposureID: exposureID, Exposure: initialSnapshot})

	events := tunnelExposureProviderEvents{
		OnEvent: func(state, url, stability, detail, errText string) {
			m.transitionMu.Lock()
			defer m.transitionMu.Unlock()
			m.mu.Lock()
			current, ok := m.exposures[exposureID]
			if !ok || current == nil || current.closing || current.closeFailed {
				m.mu.Unlock()
				return
			}
			if state != "" {
				current.State = state
			}
			if url != "" {
				current.URL = &url
			}
			if stability != "" {
				current.Stability = &stability
			}
			if detail != "" {
				current.Detail = &detail
			}
			if errText != "" {
				current.Error = &errText
			} else if state == "ready" || state == "reconnecting" || state == "connecting" {
				current.Error = nil
			}
			current.UpdatedAt = formatHostTime(time.Now())
			snapshot := m.snapshotLocked(current)
			listeners := append([]func(){}, m.listeners...)
			m.mu.Unlock()
			m.enqueueListeners(listeners)
			m.emitEvent(tunnelManagerEvent{Kind: "exposure.changed", ExposureID: exposureID, Error: errText, Exposure: snapshot})
		},
		OnClosed: func(errText string) {
			m.transitionMu.Lock()
			defer m.transitionMu.Unlock()
			m.mu.Lock()
			current, ok := m.exposures[exposureID]
			if !ok || current == nil || current.closing || current.closeFailed {
				m.mu.Unlock()
				return
			}
			message := errText
			if message == "" {
				message = "The tunnel provider closed the tunnel"
			}
			current.State = "error"
			current.Error = &message
			current.UpdatedAt = formatHostTime(time.Now())
			finalSnapshot := m.snapshotLocked(current)
			delete(m.exposures, exposureID)
			listeners := append([]func(){}, m.listeners...)
			m.mu.Unlock()
			m.enqueueListeners(listeners)
			m.emitEvent(tunnelManagerEvent{Kind: "exposure.changed", ExposureID: exposureID, Error: errText, Exposure: finalSnapshot})
		},
		OnCloseFailed: func(errText string) {
			m.transitionMu.Lock()
			defer m.transitionMu.Unlock()
			m.mu.Lock()
			current, ok := m.exposures[exposureID]
			if !ok || current == nil || current.closing || current.closeFailed {
				m.mu.Unlock()
				return
			}
			message := errText
			if message == "" {
				message = "The tunnel provider could not clean up its process tree"
			}
			current.State = "error"
			current.Error = &message
			current.closeFailed = true
			current.UpdatedAt = formatHostTime(time.Now())
			snapshot := m.snapshotLocked(current)
			listeners := append([]func(){}, m.listeners...)
			m.mu.Unlock()
			m.enqueueListeners(listeners)
			m.emitEvent(tunnelManagerEvent{Kind: "exposure.changed", ExposureID: exposureID, Error: message, Exposure: snapshot})
		},
	}
	handle, err := provider.Open(ctx, exposureID, target, events)
	if err != nil {
		m.transitionMu.Lock()
		m.mu.Lock()
		var finalSnapshot map[string]any
		if current, ok := m.exposures[exposureID]; ok && current != nil {
			current.State = "error"
			message := err.Error()
			current.Error = &message
			current.UpdatedAt = formatHostTime(time.Now())
			finalSnapshot = m.snapshotLocked(current)
			delete(m.exposures, exposureID)
		}
		listeners := append([]func(){}, m.listeners...)
		m.mu.Unlock()
		m.enqueueListeners(listeners)
		if finalSnapshot != nil {
			m.emitEvent(tunnelManagerEvent{Kind: "exposure.changed", ExposureID: exposureID, Error: err.Error(), Exposure: finalSnapshot})
		}
		m.transitionMu.Unlock()
		return nil, newHostError("open_failed", err.Error())
	}
	m.mu.Lock()
	if current, ok := m.exposures[exposureID]; ok && current != nil && !current.closing {
		current.Handle = handle
		snapshot := m.snapshotLocked(current)
		m.mu.Unlock()
		return snapshot, nil
	}
	m.mu.Unlock()
	if handle != nil {
		if err := handle.Close(); err != nil {
			return nil, newHostError("aborted", fmt.Sprintf("Tunnel exposure was closed while opening; cleanup failed: %v", err))
		}
	}
	return nil, newHostError("aborted", "Tunnel exposure was closed while opening")
}

func (m *tunnelExposureManager) getExposure(exposureID string) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.exposures[exposureID]
	if !ok || record == nil {
		return nil
	}
	return m.snapshotLocked(record)
}

func (m *tunnelExposureManager) snapshotExposure(exposureID string) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	if record, ok := m.exposures[exposureID]; ok {
		return m.snapshotLocked(record)
	}
	return nil
}

func (m *tunnelExposureManager) closeExposure(ctx context.Context, exposureID string) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.transitionMu.Lock()
	m.mu.Lock()
	record, ok := m.exposures[exposureID]
	job := m.closeJobs[exposureID]
	start := false
	var handle tunnelExposureHandle
	if (ok && record != nil) && job == nil {
		handle = record.Handle
		job = &tunnelExposureCloseJob{done: make(chan struct{})}
		record.closing = true
		m.closeJobs[exposureID] = job
		start = true
	}
	m.mu.Unlock()
	m.transitionMu.Unlock()
	if job == nil {
		return false, nil
	}
	if start {
		go m.runExposureClose(exposureID, handle, job)
	}
	select {
	case <-job.done:
		return job.closed, job.err
	case <-ctx.Done():
		select {
		case <-job.done:
			return job.closed, job.err
		default:
			return false, ctx.Err()
		}
	}
}

// runExposureClose owns one cleanup attempt. The manager tracks the job so a caller whose
// request context cancels can stop waiting without detaching the cleanup, and shutdown can join
// the same attempt instead of closing the handle twice.
func (m *tunnelExposureManager) runExposureClose(exposureID string, handle tunnelExposureHandle, job *tunnelExposureCloseJob) {
	var closeErr error
	if handle != nil {
		closeErr = handle.Close()
	}

	m.transitionMu.Lock()
	m.mu.Lock()
	current, ok := m.exposures[exposureID]
	if !ok || current == nil {
		m.mu.Unlock()
		m.transitionMu.Unlock()
		job.closed = false
		job.err = nil
	} else if closeErr != nil {
		current.closing = false
		current.closeFailed = true
		message := fmt.Sprintf("Could not close tunnel: %v", closeErr)
		current.State = "error"
		current.Error = &message
		current.UpdatedAt = formatHostTime(time.Now())
		snapshot := m.snapshotLocked(current)
		listeners := append([]func(){}, m.listeners...)
		m.mu.Unlock()
		m.enqueueListeners(listeners)
		m.emitEvent(tunnelManagerEvent{Kind: "exposure.changed", ExposureID: exposureID, Error: message, Exposure: snapshot})
		m.transitionMu.Unlock()
		job.closed = false
		job.err = fmt.Errorf("could not close tunnel: %w", closeErr)
	} else {
		current.Handle = nil
		current.closing = false
		current.closeFailed = false
		current.State = "closed"
		current.Error = nil
		current.UpdatedAt = formatHostTime(time.Now())
		finalSnapshot := m.snapshotLocked(current)
		delete(m.exposures, exposureID)
		listeners := append([]func(){}, m.listeners...)
		m.mu.Unlock()
		m.enqueueListeners(listeners)
		m.emitEvent(tunnelManagerEvent{Kind: "exposure.changed", ExposureID: exposureID, Exposure: finalSnapshot})
		m.transitionMu.Unlock()
		job.closed = true
		job.err = nil
	}
	m.mu.Lock()
	if m.closeJobs[exposureID] == job {
		delete(m.closeJobs, exposureID)
	}
	m.mu.Unlock()
	close(job.done)
}

func (m *tunnelExposureManager) joinActiveCloseJobs() {
	for {
		m.mu.Lock()
		jobs := make([]*tunnelExposureCloseJob, 0, len(m.closeJobs))
		for _, job := range m.closeJobs {
			jobs = append(jobs, job)
		}
		m.mu.Unlock()
		if len(jobs) == 0 {
			return
		}
		for _, job := range jobs {
			<-job.done
		}
	}
}

func (m *tunnelExposureManager) close() error {
	m.stopDelivery()
	m.mu.Lock()
	ids := make([]string, 0, len(m.exposures))
	for id := range m.exposures {
		ids = append(ids, id)
	}
	m.listeners = nil
	m.mu.Unlock()
	var closeErrors []error
	for _, id := range ids {
		if _, err := m.closeExposure(context.Background(), id); err != nil {
			closeErrors = append(closeErrors, err)
		}
	}
	m.joinActiveCloseJobs()
	return errors.Join(closeErrors...)
}

// --- RPC handlers ---

func (s *Server) tunnelExposureRPCPayload() []map[string]any {
	if s.tunnelManager == nil {
		return []map[string]any{}
	}
	return s.tunnelManager.listExposures()
}

func (s *Server) handleTunnelProvidersList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	providers := []map[string]any{}
	if s.tunnelManager != nil {
		providers = s.tunnelManager.listProviders(ctx)
	}
	_ = s.sendSessionMsg(ctx, sink, "tunnel.providers.list.response", map[string]any{
		"requestId": req.RequestID, "providers": providers,
	})
}

func (s *Server) handleTunnelExposureEvent(event tunnelManagerEvent) {
	if event.Kind != "exposure.changed" || event.Exposure == nil {
		return
	}
	if id, _ := event.Exposure["id"].(string); id != "" {
		if workspaceID, ok := workspaceIDFromScriptTunnelExposureID(id); ok {
			s.broadcastScriptStatus(workspaceID)
		}
	}
	s.mu.Lock()
	observers := make(map[frameSink]string, len(s.tunnelExposureSubscriptions))
	for sink, subID := range s.tunnelExposureSubscriptions {
		if s.connections[sink] && subID != "" {
			observers[sink] = subID
		}
	}
	s.mu.Unlock()
	for sink, subID := range observers {
		sendCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = s.sendSessionMsg(sendCtx, sink, "tunnel.exposure.changed", map[string]any{
			"subscriptionId": subID, "exposure": event.Exposure,
		})
		cancel()
	}
}

func (s *Server) handleTunnelExposuresList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		Observe   bool   `json:"observe"`
	}
	_ = json.Unmarshal(raw, &req)
	exposures := s.tunnelExposureRPCPayload()
	payload := map[string]any{"requestId": req.RequestID, "exposures": exposures}
	if req.Observe {
		subID := newClientSubscriptionID()
		s.mu.Lock()
		if s.connections[sink] {
			if s.tunnelExposureSubscriptions == nil {
				s.tunnelExposureSubscriptions = make(map[frameSink]string)
			}
			s.tunnelExposureSubscriptions[sink] = subID
			payload["subscriptionId"] = subID
		}
		s.mu.Unlock()
	} else {
		s.mu.Lock()
		delete(s.tunnelExposureSubscriptions, sink)
		s.mu.Unlock()
	}
	_ = s.sendSessionMsg(ctx, sink, "tunnel.exposures.list.response", payload)
}

func (s *Server) handleTunnelExposureOpen(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID  string `json:"requestId"`
		ProviderID string `json:"providerId"`
		Host       string `json:"host"`
		Port       int    `json:"port"`
		ID         string `json:"id"`
		Label      string `json:"label"`
		Slug       string `json:"slug"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "tunnel.exposure.open.request",
			"code": "invalid_target", "error": "Invalid tunnel exposure request",
		})
		return
	}
	if s.tunnelManager == nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "tunnel.exposure.open.request",
			"code": "handler_error", "error": "Tunnel exposure manager is unavailable",
		})
		return
	}
	exposure, err := s.tunnelManager.open(ctx, struct {
		providerID string
		host       string
		port       int
		id         string
		label      string
		slug       string
	}{providerID: req.ProviderID, host: req.Host, port: req.Port, id: req.ID, label: req.Label, slug: req.Slug})
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "tunnel.exposure.open.request",
			"code": err.code, "error": err.message,
		})
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "tunnel.exposure.open.response", map[string]any{
		"requestId": req.RequestID, "exposure": exposure,
	})
}

func (s *Server) handleTunnelExposureClose(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID  string `json:"requestId"`
		ExposureID string `json:"exposureId"`
	}
	_ = json.Unmarshal(raw, &req)
	closed := false
	var closeErr error
	if s.tunnelManager != nil {
		closed, closeErr = s.tunnelManager.closeExposure(ctx, req.ExposureID)
	}
	if closeErr != nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId":   req.RequestID,
			"requestType": "tunnel.exposure.close.request",
			"code":        "handler_error",
			"error":       closeErr.Error(),
		})
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "tunnel.exposure.close.response", map[string]any{
		"requestId": req.RequestID, "exposureId": req.ExposureID, "closed": closed,
	})
}
