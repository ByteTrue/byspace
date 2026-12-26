package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/ByteTrue/byspace/internal/home"
)

type hostError struct {
	code     string
	message  string
	serverID string
}

func (e *hostError) Error() string { return e.message }
func (e *hostError) Code() string  { return e.code }

func newHostError(code, message string) *hostError {
	return &hostError{code: code, message: message}
}

func (e *hostError) withServerID(serverID string) *hostError {
	copy := *e
	copy.serverID = serverID
	return &copy
}

type hostSource struct {
	ID  string `json:"id"`
	Key string `json:"key"`
}

type hostErrorSummary struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type storedConnectedHost struct {
	RegistrationID    string            `json:"registrationId"`
	ServerID          *string           `json:"serverId"`
	Connection        string            `json:"connection"`
	Label             *string           `json:"label"`
	Metadata          map[string]string `json:"metadata"`
	Source            hostSource        `json:"source"`
	Enabled           bool              `json:"enabled"`
	Status            string            `json:"status"`
	TargetDescription string            `json:"targetDescription"`
	LastOnlineAt      *string           `json:"lastOnlineAt"`
	NextRetryAt       *string           `json:"nextRetryAt"`
	Error             *hostErrorSummary `json:"error"`
	Version           *string           `json:"version,omitempty"`
	Permissions       []string          `json:"permissions,omitempty"`
	ConnectedAt       *string           `json:"connectedAt,omitempty"`

	// Internal, not persisted.
	generation uint64
}

type hostActor struct {
	SourceID      string
	ManageSources bool
}

type hostAddInput struct {
	Connection string
	Label      *string
	Metadata   map[string]string
	SourceKey  *string
}

type hostUpdateInput struct {
	Label           *string
	HasLabel        bool
	LabelNull       bool
	Metadata        map[string]string
	HasMetadata     bool
	Enabled         *bool
	Connection      *string
	ReplaceIdentity bool
}

type connectedHosts struct {
	server *Server

	homeDir      string
	path         string
	selfServerID string
	selfLabel    string
	selfVersion  string

	mu               sync.Mutex
	rows             []*storedConnectedHost
	live             map[string]*hostLinkLive
	closed           bool
	nextGen          uint64
	activeRouteCount atomic.Int64
	// wg tracks each long-lived runLink supervisor so close waits for them to exit.
	wg sync.WaitGroup

	onChanged func()
}

type hostLinkLive struct {
	registrationID string
	generation     uint64
	cancel         context.CancelFunc
	conn           *hostLinkConnection
}

type hostLinkOutboundRoute struct {
	conn             *hostLinkConnection
	registrationID   string
	routeID          string
	scopeID          string
	sourceID         string
	originSessionID  string
	permissions      []string
	expectedServerID string
	flowControl      bool
	helloSent        bool
	verified         bool
	closed           bool
	receivedFrames   uint64
	handshakeTimer   *time.Timer
	releaseOnce      sync.Once
	mu               sync.Mutex
	onFrame          func(data string) error
	onBinary         func(data []byte) error
	onEnded          func(code, message string)
}

func newConnectedHosts(homeDir string, server *Server) *connectedHosts {
	label := "BySpace"
	if hostname, err := os.Hostname(); err == nil && strings.TrimSpace(hostname) != "" {
		label = hostname
	}
	version := ""
	if server != nil {
		version = server.version
	}
	hosts := &connectedHosts{
		server:       server,
		homeDir:      homeDir,
		path:         filepath.Join(homeDir, "hosts.json"),
		selfServerID: server.ServerID(),
		selfLabel:    label,
		selfVersion:  version,
		live:         make(map[string]*hostLinkLive),
	}
	if err := hosts.load(); err != nil {
		// A corrupted hosts file is surfaced through list errors rather than preventing boot.
		hosts.rows = []*storedConnectedHost{}
	}
	return hosts
}

func (r *connectedHosts) load() error {
	raw, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		r.rows = []*storedConnectedHost{}
		return nil
	}
	if err != nil {
		return err
	}
	var rows []*storedConnectedHost
	if err := json.Unmarshal(raw, &rows); err != nil {
		return err
	}
	now := formatHostTime(time.Now())
	_ = now
	for _, row := range rows {
		if row == nil || row.RegistrationID == "" || row.Connection == "" {
			return fmt.Errorf("invalid hosts file")
		}
		if row.Metadata == nil {
			row.Metadata = map[string]string{}
		}
		if row.Enabled {
			row.Status = "connecting"
		} else {
			row.Status = "disabled"
		}
		row.NextRetryAt = nil
		row.Error = nil
		row.Permissions = nil
		row.Version = nil
		row.ConnectedAt = nil
	}
	r.rows = rows
	return nil
}

func formatHostTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func (r *connectedHosts) persistLocked(rows []*storedConnectedHost) error {
	if err := os.MkdirAll(r.homeDir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		return err
	}
	return home.WriteAtomic(r.path, append(raw, '\n'), 0o600)
}

func (r *connectedHosts) notifyChanged() {
	if r.onChanged != nil {
		go r.onChanged()
	}
}

func (r *connectedHosts) startLocked(row *storedConnectedHost) {
	if r.closed || !row.Enabled {
		return
	}
	r.nextGen++
	row.generation = r.nextGen
	ctx, cancel := context.WithCancel(context.Background())
	live := &hostLinkLive{registrationID: row.RegistrationID, generation: row.generation, cancel: cancel}
	if old, ok := r.live[row.RegistrationID]; ok && old.cancel != nil {
		old.cancel()
	}
	r.live[row.RegistrationID] = live
	regID := row.RegistrationID
	generation := row.generation
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.runLink(ctx, regID, generation, live)
	}()
}

func (r *connectedHosts) stopLinkLocked(registrationID, routeCode, routeMessage string) {
	if routeCode == "" {
		routeCode = "host_offline"
	}
	if routeMessage == "" {
		routeMessage = "Host connection closed"
	}
	if live, ok := r.live[registrationID]; ok {
		if live.conn != nil {
			// Close the routes with the requested reason before the connection teardown
			// overwrites the close code with host_offline.
			live.conn.closeWithCode(routeCode, routeMessage)
		}
		if live.cancel != nil {
			live.cancel()
		}
		delete(r.live, registrationID)
	}
	r.closeRoutesForRegistrationLocked(registrationID, routeCode, routeMessage)
}

func (r *connectedHosts) acquireRouteSlot() bool {
	for {
		current := r.activeRouteCount.Load()
		if current >= 128 {
			return false
		}
		if r.activeRouteCount.CompareAndSwap(current, current+1) {
			return true
		}
	}
}

func (r *connectedHosts) releaseRouteSlot() {
	r.activeRouteCount.Add(-1)
}

func (r *connectedHosts) closeRoutesForRegistrationLocked(registrationID, code, message string) {
	var callbacks []func()
	for _, live := range r.live {
		if live.conn != nil {
			callbacks = append(callbacks, live.conn.collectRouteClosers(registrationID, code, message)...)
		}
	}
	for _, callback := range callbacks {
		go callback()
	}
}

func (r *connectedHosts) registerLiveConn(registrationID string, generation uint64, conn *hostLinkConnection) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	live := r.live[registrationID]
	if r.closed || live == nil || live.generation != generation {
		return false
	}
	live.conn = conn
	return true
}

func (r *connectedHosts) list() map[string]any {
	r.mu.Lock()
	rows := append([]*storedConnectedHost(nil), r.rows...)
	r.mu.Unlock()
	hosts := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		r.mu.Lock()
		hosts = append(hosts, hostSummary(row))
		r.mu.Unlock()
	}
	return map[string]any{
		"self":  map[string]any{"serverId": r.selfServerID, "label": r.selfLabel},
		"hosts": hosts,
	}
}

func hostNullableString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func hostSummary(row *storedConnectedHost) map[string]any {
	metadata := map[string]string{}
	for key, value := range row.Metadata {
		metadata[key] = value
	}
	summary := map[string]any{
		"registrationId":    row.RegistrationID,
		"serverId":          hostNullableString(row.ServerID),
		"label":             hostNullableString(row.Label),
		"source":            map[string]any{"id": row.Source.ID, "key": row.Source.Key},
		"metadata":          metadata,
		"enabled":           row.Enabled,
		"status":            row.Status,
		"targetDescription": row.TargetDescription,
		"lastOnlineAt":      hostNullableString(row.LastOnlineAt),
		"nextRetryAt":       hostNullableString(row.NextRetryAt),
	}
	if row.Error != nil {
		summary["error"] = map[string]any{"code": row.Error.Code, "message": row.Error.Message}
	} else {
		summary["error"] = nil
	}
	if row.Status == "online" && row.Version != nil {
		summary["version"] = *row.Version
	}
	if row.Status == "online" && row.Permissions != nil {
		summary["permissions"] = append([]string(nil), row.Permissions...)
	}
	if row.Status == "online" && row.ConnectedAt != nil {
		summary["connectedAt"] = *row.ConnectedAt
	}
	return summary
}

func validateHostMetadata(metadata map[string]string) *hostError {
	for key, value := range metadata {
		if utf8.RuneCountInString(key) > 256 || utf8.RuneCountInString(value) > 4096 {
			return newHostError("invalid_input", "Host metadata is invalid")
		}
	}
	return nil
}

func sameHostMetadata(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if b[key] != value {
			return false
		}
	}
	return true
}

func (r *connectedHosts) add(input hostAddInput, actor hostActor) (map[string]any, *hostError) {
	if len(input.Connection) == 0 || len(input.Connection) > 16384 {
		return nil, &hostError{code: "invalid_connection", message: invalidHostConnection().Error()}
	}
	target, err := parseHostTarget(input.Connection)
	if err != nil {
		return nil, err.(*hostError)
	}
	label, labelErr := hostLabelForTarget(input.Label, target)
	if labelErr != nil {
		return nil, labelErr
	}
	if metadataErr := validateHostMetadata(input.Metadata); metadataErr != nil {
		return nil, metadataErr
	}
	metadata := map[string]string{}
	for key, value := range input.Metadata {
		metadata[key] = value
	}
	sourceKey := ""
	if input.SourceKey != nil {
		rawSourceKey := *input.SourceKey
		trimmed := strings.TrimSpace(rawSourceKey)
		if trimmed == "" {
			return nil, newHostError("invalid_input", "Host source key is invalid")
		}
		if utf8.RuneCountInString(rawSourceKey) > 256 {
			return nil, newHostError("invalid_input", "Host source key is too long")
		}
		sourceKey = trimmed
	}
	if sourceKey == "" {
		sourceKey = randomHostUUID()
	}
	source := hostSource{ID: actor.SourceID, Key: sourceKey}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, newHostError("host_offline", "Daemon is stopping")
	}
	for _, row := range r.rows {
		if row.Source.ID == source.ID && row.Source.Key == source.Key {
			if row.Connection == input.Connection &&
				hostLabelsEqual(row.Label, label) &&
				sameHostMetadata(row.Metadata, metadata) {
				return hostSummary(row), nil
			}
			return nil, newHostError("source_conflict", "This source key already exists. Update its registration explicitly.")
		}
	}
	if len(r.rows) >= 128 {
		return nil, newHostError("resource_limit", "Remove a host before adding another (limit 128)")
	}
	row := &storedConnectedHost{
		RegistrationID:    "hst_" + randomHostUUID(),
		ServerID:          nil,
		Connection:        input.Connection,
		Label:             cloneStringPtr(label),
		Metadata:          metadata,
		Source:            source,
		Enabled:           true,
		Status:            "connecting",
		TargetDescription: target.description,
	}
	if err := r.persistLocked(append(append([]*storedConnectedHost{}, r.rows...), row)); err != nil {
		return nil, newHostError("handler_error", "Could not save host registration")
	}
	r.rows = append(r.rows, row)
	r.startLocked(row)
	summary := hostSummary(row)
	r.notifyChanged()
	return summary, nil
}

// hostLabelForTarget applies a relay offer's display label only when the caller gave no explicit
// host label. Explicit labels always win, including across later connection updates.
func hostLabelForTarget(explicit *string, target *hostTarget) (*string, *hostError) {
	if explicit != nil {
		if len([]rune(*explicit)) > 256 {
			return nil, newHostError("invalid_input", "Host label is too long")
		}
		return explicit, nil
	}
	if target.relay != nil {
		label := strings.TrimSpace(target.relay.Label)
		if label != "" {
			if len([]rune(label)) > 256 {
				return nil, newHostError("invalid_input", "Host label is too long")
			}
			return &label, nil
		}
	}
	return nil, nil
}

func hostLabelsEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func cloneStringPtr(value *string) *string {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func randomHostUUID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return hex.EncodeToString(make([]byte, 16))
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	hexed := hex.EncodeToString(buf)
	return hexed[0:8] + "-" + hexed[8:12] + "-" + hexed[12:16] + "-" + hexed[16:20] + "-" + hexed[20:32]
}

func (r *connectedHosts) rowLocked(id string) *storedConnectedHost {
	for _, row := range r.rows {
		if row.RegistrationID == id {
			return row
		}
	}
	return nil
}

func (r *connectedHosts) update(id string, patch hostUpdateInput, actor hostActor) (map[string]any, *hostError) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, newHostError("host_offline", "Daemon is stopping")
	}
	previous := r.rowLocked(id)
	if previous == nil {
		return nil, newHostError("host_unknown", "Unknown host registration")
	}
	if patch.HasLabel && !patch.LabelNull && patch.Label != nil && len([]rune(*patch.Label)) > 256 {
		return nil, newHostError("invalid_input", "Host label is too long")
	}
	if patch.HasMetadata {
		if metadataErr := validateHostMetadata(patch.Metadata); metadataErr != nil {
			return nil, metadataErr
		}
	}
	var target *hostTarget
	if patch.Connection != nil {
		if *patch.Connection == "" || len(*patch.Connection) > 16384 {
			return nil, &hostError{code: "invalid_connection", message: invalidHostConnection().Error()}
		}
		parsed, err := parseHostTarget(*patch.Connection)
		if err != nil {
			return nil, err.(*hostError)
		}
		target = parsed
	}
	changesConnection := patch.Connection != nil || patch.HasMetadata || patch.ReplaceIdentity
	if changesConnection && actor.SourceID != previous.Source.ID && !actor.ManageSources {
		return nil, newHostError("permission_denied", "Only the source or access manager can replace its connection and metadata")
	}
	if patch.ReplaceIdentity && patch.Connection == nil {
		return nil, newHostError("invalid_connection", "Identity replacement requires a replacement connection")
	}
	next := *previous
	next.Metadata = map[string]string{}
	for key, value := range previous.Metadata {
		next.Metadata[key] = value
	}
	if patch.HasLabel {
		if patch.LabelNull {
			next.Label = nil
		} else {
			next.Label = cloneStringPtr(patch.Label)
		}
	}
	if patch.HasMetadata {
		next.Metadata = map[string]string{}
		for key, value := range patch.Metadata {
			next.Metadata[key] = value
		}
	}
	if patch.Enabled != nil {
		next.Enabled = *patch.Enabled
	}
	if patch.Connection != nil {
		next.Connection = *patch.Connection
		next.TargetDescription = target.description
		if !patch.HasLabel && next.Label == nil {
			label, labelErr := hostLabelForTarget(nil, target)
			if labelErr != nil {
				return nil, labelErr
			}
			next.Label = cloneStringPtr(label)
		}
	}
	if patch.ReplaceIdentity {
		next.ServerID = nil
	}
	restart := patch.Connection != nil || patch.Enabled != nil || patch.ReplaceIdentity
	if restart {
		if next.Enabled {
			next.Status = "connecting"
		} else {
			next.Status = "disabled"
		}
		next.Error = nil
		next.NextRetryAt = nil
	}
	nextRow := &next
	nextRow.generation = previous.generation
	rows := make([]*storedConnectedHost, 0, len(r.rows))
	for _, row := range r.rows {
		if row == previous {
			rows = append(rows, nextRow)
		} else {
			rows = append(rows, row)
		}
	}
	if err := r.persistLocked(rows); err != nil {
		return nil, newHostError("handler_error", "Could not save host registration")
	}
	if restart {
		routeCode := "host_offline"
		if !next.Enabled {
			routeCode = "host_disabled"
		}
		r.stopLinkLocked(id, routeCode, "Host access was disabled, replaced or removed")
	}
	r.rows = rows
	if restart && nextRow.Enabled {
		r.startLocked(nextRow)
	}
	summary := hostSummary(nextRow)
	r.notifyChanged()
	return summary, nil
}

func (r *connectedHosts) remove(id string, actor hostActor) *hostError {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return newHostError("host_offline", "Daemon is stopping")
	}
	row := r.rowLocked(id)
	if row == nil {
		return newHostError("host_unknown", "Unknown host registration")
	}
	if actor.SourceID != row.Source.ID && !actor.ManageSources {
		return newHostError("permission_denied", "Only the source or access manager can remove this host. Disable it to stop access.")
	}
	rows := make([]*storedConnectedHost, 0, len(r.rows)-1)
	for _, entry := range r.rows {
		if entry != row {
			rows = append(rows, entry)
		}
	}
	if err := r.persistLocked(rows); err != nil {
		return newHostError("handler_error", "Could not save host registration")
	}
	r.stopLinkLocked(id, "host_unknown", "Host access was disabled, replaced or removed")
	r.rows = rows
	r.notifyChanged()
	return nil
}

func (r *connectedHosts) startAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.rows {
		if row.Enabled {
			r.startLocked(row)
		}
	}
}

func (r *connectedHosts) close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	for id := range r.live {
		r.stopLinkLocked(id, "host_offline", "Daemon is stopping")
	}
	r.rows = nil
	r.mu.Unlock()
	// No startLocked can add work after closed is set, so wait for every link supervisor.
	r.wg.Wait()
}

// --- Link runtime state transitions ---

type hostLinkAttemptError struct {
	code        string
	message     string
	terminal    bool
	unsupported bool
}

func (e *hostLinkAttemptError) Error() string { return e.message }

func (r *connectedHosts) setLinkState(registrationID string, generation uint64, mutate func(row *storedConnectedHost)) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	row := r.rowLocked(registrationID)
	if row == nil || row.generation != generation || !row.Enabled {
		return false
	}
	mutate(row)
	return true
}

func (r *connectedHosts) persistLinkState(registrationID string, generation uint64, mutate func(row *storedConnectedHost)) (map[string]any, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row := r.rowLocked(registrationID)
	if row == nil || row.generation != generation || !row.Enabled {
		return nil, false
	}
	previous := *row
	mutate(row)
	if err := r.persistLocked(r.rows); err != nil {
		*row = previous
		return nil, false
	}
	summary := hostSummary(row)
	r.notifyChanged()
	return summary, true
}

func (r *connectedHosts) handleServerInfo(registrationID string, generation uint64, info hostLinkServerInfo) *hostLinkAttemptError {
	r.mu.Lock()
	row := r.rowLocked(registrationID)
	if row == nil || row.generation != generation || !row.Enabled {
		r.mu.Unlock()
		return &hostLinkAttemptError{code: "host_offline", message: "Host registration changed", terminal: true}
	}
	if row.ServerID != nil && *row.ServerID != info.ServerID {
		mismatchMessage := "Daemon identity changed. Verify the destination and explicitly replace its identity."
		row.Status = "error"
		row.Error = &hostErrorSummary{Code: "server_id_mismatch", Message: mismatchMessage}
		row.NextRetryAt = nil
		row.Version = nil
		row.Permissions = nil
		row.ConnectedAt = nil
		_ = r.persistLocked(r.rows)
		r.mu.Unlock()
		r.notifyChanged()
		return &hostLinkAttemptError{code: "server_id_mismatch", message: mismatchMessage, terminal: true}
	}
	if row.ServerID == nil {
		discovered := info.ServerID
		row.ServerID = &discovered
		_ = r.persistLocked(r.rows)
	}
	if info.ServerID == r.selfServerID {
		selfMessage := "This connection reaches this daemon. Remove it or replace the connection."
		row.Status = "error"
		row.Error = &hostErrorSummary{Code: "self_host", Message: selfMessage}
		row.NextRetryAt = nil
		_ = r.persistLocked(r.rows)
		r.mu.Unlock()
		r.notifyChanged()
		return &hostLinkAttemptError{code: "self_host", message: selfMessage, terminal: true}
	}
	for _, other := range r.rows {
		if other != row && other.ServerID != nil && *other.ServerID == info.ServerID {
			duplicateMessage := "Another registration already owns this daemon. Remove the duplicate registration."
			row.Status = "error"
			row.Error = &hostErrorSummary{Code: "duplicate_host", Message: duplicateMessage}
			row.NextRetryAt = nil
			_ = r.persistLocked(r.rows)
			r.mu.Unlock()
			r.notifyChanged()
			return &hostLinkAttemptError{code: "duplicate_host", message: duplicateMessage, terminal: true}
		}
	}
	if !info.Features["connectedHosts"] || !info.Features["hostMultiplexing"] {
		message := "Update the destination daemon to use connected hosts; retrying automatically."
		// runLink publishes the error together with the offline status and retry deadline.
		r.mu.Unlock()
		return &hostLinkAttemptError{code: "unsupported_capability", message: message, unsupported: true}
	}
	now := formatHostTime(time.Now())
	row.Status = "online"
	row.LastOnlineAt = &now
	row.ConnectedAt = &now
	row.Error = nil
	row.NextRetryAt = nil
	if info.Version != "" {
		version := info.Version
		row.Version = &version
	} else {
		row.Version = nil
	}
	row.Permissions = append([]string(nil), info.Permissions...)
	_ = r.persistLocked(r.rows)
	r.mu.Unlock()
	r.notifyChanged()
	return nil
}

func (r *connectedHosts) setOfflineState(registrationID string, generation uint64, code, message string, nextRetry *string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row := r.rowLocked(registrationID)
	if row == nil || row.generation != generation {
		return
	}
	row.Status = "offline"
	row.Error = &hostErrorSummary{Code: code, Message: message}
	row.NextRetryAt = nextRetry
	row.Version = nil
	row.Permissions = nil
	row.ConnectedAt = nil
	r.notifyChanged()
}

func (r *connectedHosts) setTerminalError(registrationID string, generation uint64, code, message string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row := r.rowLocked(registrationID)
	if row == nil || row.generation != generation {
		return
	}
	row.Status = "error"
	row.Error = &hostErrorSummary{Code: code, Message: message}
	row.NextRetryAt = nil
	row.Version = nil
	row.Permissions = nil
	row.ConnectedAt = nil
	r.notifyChanged()
}

func (r *connectedHosts) setStatusConnecting(registrationID string, generation uint64) {
	r.mu.Lock()
	row := r.rowLocked(registrationID)
	if row == nil || row.generation != generation || !row.Enabled {
		r.mu.Unlock()
		return
	}
	changed := row.Status != "connecting" || row.NextRetryAt != nil || row.Error != nil
	row.Status = "connecting"
	row.NextRetryAt = nil
	row.Error = nil
	r.mu.Unlock()
	if changed {
		r.notifyChanged()
	}
}

// sortedHostKeys is used by tests for deterministic ordering helpers.
func sortedHostKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
