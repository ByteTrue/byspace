package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"
)

const (
	mcpApprovalTTL         = 3 * time.Minute
	mcpMaxPendingApprovals = 20
	mcpApprovalCodeTTL     = 10 * time.Minute
	mcpMaxApprovalCodes    = 10
	mcpCodeAlphabet        = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	mcpCodeLength          = 10
)

type mcpOAuthClient struct {
	ClientID     string
	Name         string
	RedirectURIs []string
}

type mcpOAuthAuthorizationRequest struct {
	Client        mcpOAuthClient
	RedirectURI   string
	CodeChallenge string
	State         string
	HasState      bool
	Resource      string
	Issuer        string
}

type mcpApprovalOutcome struct {
	State       string // pending | approved | denied
	Permissions []string
}

type mcpPendingApproval struct {
	Approval   map[string]any
	ID         string
	BrowserKey string
	Request    mcpOAuthAuthorizationRequest
	Outcome    mcpApprovalOutcome
	CreatedAt  time.Time
	ExpiresAt  time.Time
	Timer      *time.Timer
}

type mcpApprovalCode struct {
	Permissions []string
	ExpiresAt   time.Time
}

type mcpApprovalLimitError struct{ Message string }

func (e *mcpApprovalLimitError) Error() string { return e.Message }

type mcpApprovals struct {
	mu           sync.Mutex
	now          func() time.Time
	pending      map[string]*mcpPendingApproval
	order        []string
	byBrowserKey map[string]string
	codes        map[string]mcpApprovalCode
	listeners    map[int]func()
	nextSubID    int
	approvalTTL  time.Duration
}

func newMCPApprovals(now func() time.Time) *mcpApprovals {
	if now == nil {
		now = time.Now
	}
	return &mcpApprovals{
		now:          now,
		pending:      map[string]*mcpPendingApproval{},
		byBrowserKey: map[string]string{},
		codes:        map[string]mcpApprovalCode{},
		listeners:    map[int]func(){},
		approvalTTL:  mcpApprovalTTL,
	}
}

func (a *mcpApprovals) subscribe(listener func()) func() {
	a.mu.Lock()
	defer a.mu.Unlock()
	id := a.nextSubID
	a.nextSubID++
	a.listeners[id] = listener
	return func() {
		a.mu.Lock()
		delete(a.listeners, id)
		a.mu.Unlock()
	}
}

func (a *mcpApprovals) notifyListeners(listeners []func()) {
	for _, listener := range listeners {
		listener()
	}
}

func (a *mcpApprovals) listenersLocked() []func() {
	out := make([]func(), 0, len(a.listeners))
	for _, listener := range a.listeners {
		out = append(out, listener)
	}
	return out
}

func mcpVerificationCode() string {
	value, _ := rand.Int(rand.Reader, big.NewInt(1_000_000))
	digits := fmt.Sprintf("%06d", value.Int64())
	return digits[:3] + "-" + digits[3:]
}

func mcpNewApprovalCode() string {
	buf := make([]byte, mcpCodeLength)
	_, _ = rand.Read(buf)
	var builder strings.Builder
	for _, b := range buf {
		builder.WriteByte(mcpCodeAlphabet[int(b)%len(mcpCodeAlphabet)])
	}
	code := builder.String()
	return code[:5] + "-" + code[5:]
}

func normalizeMCPApprovalCode(input string) string {
	upper := strings.ToUpper(input)
	upper = strings.NewReplacer(" ", "", "-", "", "\t", "", "\n", "", "\r", "").Replace(upper)
	upper = strings.NewReplacer("I", "1", "L", "1", "O", "0").Replace(upper)
	return upper
}

func hashMCPApprovalCode(normalized string) string {
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

func mcpApprovalAttemptKey(request mcpOAuthAuthorizationRequest) string {
	return request.Client.ClientID + "\n" + request.CodeChallenge
}

func (a *mcpApprovals) removeLocked(id string, notify bool) bool {
	entry, ok := a.pending[id]
	if !ok {
		return false
	}
	if entry.Timer != nil {
		entry.Timer.Stop()
	}
	delete(a.pending, id)
	delete(a.byBrowserKey, entry.BrowserKey)
	for i, existing := range a.order {
		if existing == id {
			a.order = append(a.order[:i], a.order[i+1:]...)
			break
		}
	}
	if notify {
		a.notifyListeners(a.listenersLocked())
	}
	return true
}

func (a *mcpApprovals) pruneExpiredLocked(now time.Time) (removed bool) {
	for id, entry := range a.pending {
		if !entry.ExpiresAt.After(now) {
			if entry.Timer != nil {
				entry.Timer.Stop()
			}
			delete(a.pending, id)
			delete(a.byBrowserKey, entry.BrowserKey)
			removed = true
		}
	}
	if removed {
		filtered := a.order[:0]
		for _, id := range a.order {
			if _, ok := a.pending[id]; ok {
				filtered = append(filtered, id)
			}
		}
		a.order = filtered
	}
	for key, code := range a.codes {
		if !code.ExpiresAt.After(now) {
			delete(a.codes, key)
		}
	}
	return removed
}

func cloneApprovalPayload(entry *mcpPendingApproval) map[string]any {
	out := make(map[string]any, len(entry.Approval))
	for k, v := range entry.Approval {
		out[k] = v
	}
	return out
}

func (a *mcpApprovals) list() []map[string]any {
	a.mu.Lock()
	removed := a.pruneExpiredLocked(a.now())
	out := make([]map[string]any, 0, len(a.order))
	for _, id := range a.order {
		entry := a.pending[id]
		if entry == nil || entry.Outcome.State != "pending" {
			continue
		}
		out = append(out, cloneApprovalPayload(entry))
	}
	var listeners []func()
	if removed {
		listeners = a.listenersLocked()
	}
	a.mu.Unlock()
	a.notifyListeners(listeners)
	return out
}

func (a *mcpApprovals) open(request mcpOAuthAuthorizationRequest) (string, map[string]any, error) {
	a.mu.Lock()
	now := a.now()
	a.pruneExpiredLocked(now)
	key := mcpApprovalAttemptKey(request)
	for _, id := range a.order {
		entry := a.pending[id]
		if entry == nil || entry.Outcome.State != "pending" || !entry.ExpiresAt.After(now) {
			continue
		}
		if mcpApprovalAttemptKey(entry.Request) == key {
			cloned := cloneApprovalPayload(entry)
			browserKey := entry.BrowserKey
			a.mu.Unlock()
			return browserKey, cloned, nil
		}
	}
	if len(a.pending) >= mcpMaxPendingApprovals {
		a.mu.Unlock()
		return "", nil, &mcpApprovalLimitError{Message: "Too many sign-ins are waiting. Try again in a few minutes."}
	}
	id := randomBase64URL(12)
	browserKey := randomBase64URL(32)
	redirectHost := ""
	if parsed, err := parseMCPServerURL(request.RedirectURI); err == nil {
		redirectHost = parsed.Host
	}
	ttl := a.approvalTTL
	if ttl <= 0 {
		ttl = mcpApprovalTTL
	}
	createdAt := now.UTC().Format(time.RFC3339Nano)
	expiresAt := now.Add(ttl).UTC().Format(time.RFC3339Nano)
	approval := map[string]any{
		"id":               id,
		"clientName":       request.Client.Name,
		"redirectHost":     redirectHost,
		"verificationCode": mcpVerificationCode(),
		"createdAt":        createdAt,
		"expiresAt":        expiresAt,
	}
	entry := &mcpPendingApproval{
		Approval: approval, ID: id, BrowserKey: browserKey, Request: request,
		Outcome: mcpApprovalOutcome{State: "pending"}, CreatedAt: now, ExpiresAt: now.Add(ttl),
	}
	entry.Timer = time.AfterFunc(ttl, func() {
		a.mu.Lock()
		entry, ok := a.pending[id]
		if ok && !entry.ExpiresAt.After(a.now()) {
			a.removeLocked(id, false)
			listeners := a.listenersLocked()
			a.mu.Unlock()
			a.notifyListeners(listeners)
			return
		}
		a.mu.Unlock()
	})
	a.pending[id] = entry
	a.order = append(a.order, id)
	a.byBrowserKey[browserKey] = id
	listeners := a.listenersLocked()
	a.mu.Unlock()
	a.notifyListeners(listeners)
	return browserKey, cloneApprovalPayload(entry), nil
}

func (a *mcpApprovals) find(browserKey string) (mcpOAuthAuthorizationRequest, map[string]any, mcpApprovalOutcome, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	id, ok := a.byBrowserKey[browserKey]
	if !ok {
		return mcpOAuthAuthorizationRequest{}, nil, mcpApprovalOutcome{}, false
	}
	entry := a.pending[id]
	if entry == nil {
		delete(a.byBrowserKey, browserKey)
		return mcpOAuthAuthorizationRequest{}, nil, mcpApprovalOutcome{}, false
	}
	if !entry.ExpiresAt.After(now) {
		a.removeLocked(id, false)
		return mcpOAuthAuthorizationRequest{}, nil, mcpApprovalOutcome{}, false
	}
	outcome := entry.Outcome
	outcome.Permissions = append([]string(nil), entry.Outcome.Permissions...)
	return entry.Request, cloneApprovalPayload(entry), outcome, true
}

func (a *mcpApprovals) decide(id string, approve bool, permissions []string) bool {
	a.mu.Lock()
	now := a.now()
	entry := a.pending[id]
	if entry == nil || !entry.ExpiresAt.After(now) || entry.Outcome.State != "pending" {
		if entry != nil && !entry.ExpiresAt.After(now) {
			a.removeLocked(id, false)
		}
		a.mu.Unlock()
		return false
	}
	if approve {
		entry.Outcome = mcpApprovalOutcome{State: "approved", Permissions: append([]string(nil), permissions...)}
	} else {
		entry.Outcome = mcpApprovalOutcome{State: "denied"}
	}
	listeners := a.listenersLocked()
	a.mu.Unlock()
	a.notifyListeners(listeners)
	return true
}

func (a *mcpApprovals) redeemCode(request mcpOAuthAuthorizationRequest, input string) []string {
	a.mu.Lock()
	normalized := normalizeMCPApprovalCode(input)
	if len(normalized) != mcpCodeLength {
		a.mu.Unlock()
		return nil
	}
	now := a.now()
	a.pruneExpiredLocked(now)
	key := hashMCPApprovalCode(normalized)
	code, ok := a.codes[key]
	if !ok || !code.ExpiresAt.After(now) {
		a.mu.Unlock()
		return nil
	}
	delete(a.codes, key)
	permissions := append([]string(nil), code.Permissions...)
	attemptKey := mcpApprovalAttemptKey(request)
	var notify []func()
	for _, id := range append([]string(nil), a.order...) {
		entry := a.pending[id]
		if entry != nil && entry.Outcome.State == "pending" && entry.ExpiresAt.After(now) && mcpApprovalAttemptKey(entry.Request) == attemptKey {
			a.removeLocked(id, false)
			notify = a.listenersLocked()
			break
		}
	}
	a.mu.Unlock()
	a.notifyListeners(notify)
	return permissions
}

func (a *mcpApprovals) createCode(permissions []string) (string, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	for key, code := range a.codes {
		if !code.ExpiresAt.After(now) {
			delete(a.codes, key)
		}
	}
	if len(a.codes) >= mcpMaxApprovalCodes {
		return "", "", &mcpApprovalLimitError{Message: fmt.Sprintf("At most %d approval codes can be open. Wait for one to expire.", mcpMaxApprovalCodes)}
	}
	code := mcpNewApprovalCode()
	expiresAt := now.Add(mcpApprovalCodeTTL)
	a.codes[hashMCPApprovalCode(normalizeMCPApprovalCode(code))] = mcpApprovalCode{
		Permissions: append([]string(nil), permissions...), ExpiresAt: expiresAt,
	}
	return code, expiresAt.UTC().Format(time.RFC3339Nano), nil
}

func (a *mcpApprovals) finish(browserKey string) {
	a.mu.Lock()
	id, ok := a.byBrowserKey[browserKey]
	if !ok {
		a.mu.Unlock()
		return
	}
	entry := a.pending[id]
	delete(a.pending, id)
	delete(a.byBrowserKey, browserKey)
	for i, existing := range a.order {
		if existing == id {
			a.order = append(a.order[:i], a.order[i+1:]...)
			break
		}
	}
	var listeners []func()
	if entry != nil {
		listeners = a.listenersLocked()
	}
	a.mu.Unlock()
	a.notifyListeners(listeners)
}

func (a *mcpApprovals) clear() {
	a.mu.Lock()
	hadPending := len(a.pending) > 0
	for _, entry := range a.pending {
		if entry.Timer != nil {
			entry.Timer.Stop()
		}
	}
	a.pending = map[string]*mcpPendingApproval{}
	a.order = nil
	a.byBrowserKey = map[string]string{}
	a.codes = map[string]mcpApprovalCode{}
	listeners := a.listenersLocked()
	a.mu.Unlock()
	if hadPending {
		a.notifyListeners(listeners)
	}
}
