package server

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ByteTrue/byspace/internal/store"
)

// Daemon password lifecycle, ported from daemon-password-store.ts and password-attempt-limiter.ts.
//
// The store is the single owner of the live hash: the config file carries the persisted bcrypt
// hash, but a running daemon must pick up changes without a restart, track a change version so an
// in-flight verification cannot admit a socket after a rotation, and pace repeated failures across
// every auth surface (HTTP bearer, WebSocket hello, and current-password verification).

const daemonPasswordMaxUTF8Bytes = 72

const (
	daemonPasswordErrManagedByEnv          = "managed_by_env"
	daemonPasswordErrCurrentPasswordNeeded = "current_password_required"
	daemonPasswordErrIncorrectPassword     = "incorrect_password"
	daemonPasswordErrInvalidPassword       = "invalid_password"
	daemonPasswordErrThrottled             = "throttled"
)

type daemonPasswordError struct {
	code    string
	message string
}

func (e *daemonPasswordError) Error() string { return e.message }
func (e *daemonPasswordError) Code() string  { return e.code }

func newDaemonPasswordError(code, message string) *daemonPasswordError {
	return &daemonPasswordError{code: code, message: message}
}

type passwordVerifyResult struct {
	OK        bool
	Throttled bool
}

type passwordLimiterOptions struct {
	maxConcurrent *int
	maxQueued     *int
	freeFailures  *int
	baseBackoffMs *int64
	maxBackoffMs  *int64
	resetWindowMs *int64
	now           func() int64
	sleep         func(int64)
}

type passwordAttemptLimiter struct {
	mu            sync.Mutex
	maxQueued     int
	freeFailures  int
	baseBackoffMs int64
	maxBackoffMs  int64
	resetWindowMs int64
	now           func() int64
	sleep         func(int64)
	active        int
	sleepers      int
	slots         chan struct{}
	pending       int
	reset         chan struct{}
	sources       map[string]*passwordSource
	sequence      uint64
}

func newPasswordAttemptLimiter(options passwordLimiterOptions) *passwordAttemptLimiter {
	maxConcurrent := 2
	if options.maxConcurrent != nil {
		maxConcurrent = *options.maxConcurrent
	}
	if maxConcurrent < 1 {
		maxConcurrent = 1
	}
	maxQueued := 16
	if options.maxQueued != nil {
		maxQueued = *options.maxQueued
	}
	if maxQueued < 0 {
		maxQueued = 0
	}
	freeFailures := 3
	if options.freeFailures != nil {
		freeFailures = *options.freeFailures
	}
	if freeFailures < 0 {
		freeFailures = 0
	}
	baseBackoffMs := int64(500)
	if options.baseBackoffMs != nil {
		baseBackoffMs = *options.baseBackoffMs
	}
	if baseBackoffMs < 0 {
		baseBackoffMs = 0
	}
	maxBackoffMs := int64(5000)
	if options.maxBackoffMs != nil {
		maxBackoffMs = *options.maxBackoffMs
	}
	if maxBackoffMs < baseBackoffMs {
		maxBackoffMs = baseBackoffMs
	}
	resetWindowMs := int64(60_000)
	if options.resetWindowMs != nil {
		resetWindowMs = *options.resetWindowMs
	}
	if resetWindowMs < 0 {
		resetWindowMs = 0
	}
	now := options.now
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	return &passwordAttemptLimiter{
		slots:   make(chan struct{}, maxConcurrent),
		reset:   make(chan struct{}),
		sources: make(map[string]*passwordSource),

		maxQueued:     maxQueued,
		freeFailures:  freeFailures,
		baseBackoffMs: baseBackoffMs,
		maxBackoffMs:  maxBackoffMs,
		resetWindowMs: resetWindowMs,
		now:           now,
		sleep:         options.sleep,
	}
}

// The empty key preserves the shared budget for callers without a resolved source.
const (
	passwordSourceLimit      = 1024
	passwordPendingPerSource = 2
)

type passwordSource struct {
	shared        bool
	reset         <-chan struct{}
	pending       int
	lastUsed      uint64
	failures      int
	lastFailureAt int64
	nextSlotAt    int64
	cooling       bool
}

func (l *passwordAttemptLimiter) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	close(l.reset)
	l.reset = make(chan struct{})
	clear(l.sources)
	l.pending = l.active
	l.sleepers = 0
	// Running comparisons still count against the global budget until they return.
}

func (l *passwordAttemptLimiter) evictIdleSource() bool {
	var oldest *passwordSource
	var key string
	for k, b := range l.sources {
		if b.pending != 0 {
			continue
		}
		isOlder := oldest == nil || b.lastUsed < oldest.lastUsed
		if isOlder {
			key, oldest = k, b
		}
	}
	if oldest == nil {
		return false
	}
	delete(l.sources, key)
	return true
}

// begin binds a request to its password generation before the store unlocks.
// Pending includes sleepers, queued requests and executing comparisons.
func (l *passwordAttemptLimiter) begin(key string) *passwordSource {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending >= cap(l.slots)+l.maxQueued {
		return nil
	}
	b := l.sources[key]
	if b == nil {
		noRoom := len(l.sources) >= passwordSourceLimit && !l.evictIdleSource()
		if noRoom {
			return nil
		}
		b = &passwordSource{reset: l.reset, shared: key == ""}
		l.sources[key] = b
	}
	sourceBusy := !b.shared && (b.pending >= passwordPendingPerSource || b.cooling)
	if sourceBusy {
		return nil
	}
	l.sequence++
	b.lastUsed = l.sequence
	b.pending++
	l.pending++
	return b
}

func (l *passwordAttemptLimiter) computeBackoffMs(failures int) int64 {
	if failures <= l.freeFailures || l.baseBackoffMs == 0 {
		return 0
	}
	backoff := l.baseBackoffMs
	for i := 0; i < failures-l.freeFailures-1; i++ {
		if backoff >= l.maxBackoffMs {
			return l.maxBackoffMs
		}
		backoff *= 2
	}
	if backoff > l.maxBackoffMs {
		return l.maxBackoffMs
	}
	return backoff
}

func (l *passwordAttemptLimiter) expireHistory(b *passwordSource, now int64) {
	expired := b.failures > 0 && now-b.lastFailureAt >= l.resetWindowMs
	if expired {
		b.failures = 0
		b.nextSlotAt = 0
	}
}

func (l *passwordAttemptLimiter) wait(b *passwordSource, ms int64) {
	if l.sleep != nil {
		l.sleep(ms)
		return
	}
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-b.reset:
	}
}

// Recheck pacing after waiting for capacity. A previous comparison may
// have failed while this request was queued.
func (l *passwordAttemptLimiter) acquire(b *passwordSource) bool {
	for {
		select {
		case <-b.reset:
			return false
		case l.slots <- struct{}{}:
		}
		l.mu.Lock()
		unavailable := b.reset != l.reset || b.cooling
		if unavailable {
			l.mu.Unlock()
			<-l.slots
			return false
		}
		now := l.now()
		l.expireHistory(b, now)
		ms := max(0, b.nextSlotAt-now)
		if ms == 0 {
			l.mu.Unlock()
			return true
		}
		// Unresolved callers keep the original shared slot and reservation order.
		if b.shared {
			b.nextSlotAt += l.computeBackoffMs(b.failures)
			l.mu.Unlock()
			l.wait(b, ms)
			select {
			case <-b.reset:
				<-l.slots
				return false
			default:
				return true
			}
		}
		if l.sleepers >= l.maxQueued {
			l.mu.Unlock()
			<-l.slots
			return false
		}
		l.sleepers++
		b.cooling = true
		l.mu.Unlock()
		<-l.slots
		l.wait(b, ms)
		l.mu.Lock()
		if b.reset == l.reset {
			l.sleepers--
		}
		b.cooling = false
		l.mu.Unlock()
	}
}

func (l *passwordAttemptLimiter) run(b *passwordSource, verify func() bool) passwordVerifyResult {
	if b == nil {
		return passwordVerifyResult{Throttled: true}
	}
	active := false
	defer func() {
		l.mu.Lock()
		b.pending--
		if active {
			l.active--
		}
		charged := active || b.reset == l.reset
		if charged {
			l.pending--
		}
		l.mu.Unlock()
	}()
	if !l.acquire(b) {
		return passwordVerifyResult{Throttled: true}
	}
	defer func() { <-l.slots }()
	l.mu.Lock()
	if b.reset != l.reset {
		l.mu.Unlock()
		return passwordVerifyResult{}
	}
	l.active++
	active = true
	l.mu.Unlock()
	ok := verify()
	l.mu.Lock()
	defer l.mu.Unlock()
	if b.reset != l.reset {
		return passwordVerifyResult{}
	}
	if ok {
		b.failures = 0
		b.nextSlotAt = 0
	} else {
		now := l.now()
		l.expireHistory(b, now)
		b.failures++
		b.lastFailureAt = now
		b.nextSlotAt = max(b.nextSlotAt, b.lastFailureAt+l.computeBackoffMs(b.failures))
	}
	return passwordVerifyResult{OK: ok}
}

func (l *passwordAttemptLimiter) Run(verify func() bool) passwordVerifyResult {
	return l.run(l.begin(""), verify)
}

type daemonPasswordStatus struct {
	Configured   bool
	ManagedByEnv bool
}

type daemonPasswordChange struct {
	PasswordConfigured bool
	PreviousConfigured bool
	Changed            bool
}

type setDaemonPasswordInput struct {
	source            string
	Password          *string
	CurrentPassword   string
	IsLocalCredential bool
}

type daemonPasswordStoreOptions struct {
	initialHash     string
	managedByEnv    bool
	limiter         *passwordAttemptLimiter
	persistHash     func(string) error
	hashPassword    func(string) (string, error)
	comparePassword func(candidate, hash string) bool
}

type daemonPasswordStore struct {
	stateMu         sync.Mutex
	mutationMu      sync.Mutex
	hash            string
	version         uint64
	managedByEnv    bool
	limiter         *passwordAttemptLimiter
	persistHash     func(string) error
	hashPassword    func(string) (string, error)
	comparePassword func(candidate, hash string) bool
}

func normalizeDaemonPasswordHash(hash string) string {
	return strings.TrimSpace(hash)
}

func newDaemonPasswordStore(options daemonPasswordStoreOptions) *daemonPasswordStore {
	limiter := options.limiter
	if limiter == nil {
		limiter = newPasswordAttemptLimiter(passwordLimiterOptions{})
	}
	hashPassword := options.hashPassword
	if hashPassword == nil {
		hashPassword = store.HashDaemonPassword
	}
	comparePassword := options.comparePassword
	if comparePassword == nil {
		comparePassword = func(candidate, hash string) bool {
			return store.VerifyDaemonPassword(hash, candidate)
		}
	}
	return &daemonPasswordStore{
		hash:            normalizeDaemonPasswordHash(options.initialHash),
		managedByEnv:    options.managedByEnv,
		limiter:         limiter,
		persistHash:     options.persistHash,
		hashPassword:    hashPassword,
		comparePassword: comparePassword,
	}
}

func (s *daemonPasswordStore) snapshot() (string, uint64) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.hash, s.version
}

func (s *daemonPasswordStore) getHash() string {
	hash, _ := s.snapshot()
	return hash
}

func (s *daemonPasswordStore) getStatus() daemonPasswordStatus {
	hash := s.getHash()
	return daemonPasswordStatus{Configured: hash != "", ManagedByEnv: s.managedByEnv}
}

func (s *daemonPasswordStore) verify(candidate string) passwordVerifyResult {
	return s.verifyFrom("", candidate)
}

func (s *daemonPasswordStore) verifyFrom(source, candidate string) passwordVerifyResult {
	s.stateMu.Lock()
	hash, versionBefore := s.hash, s.version
	if hash == "" {
		s.stateMu.Unlock()
		return passwordVerifyResult{OK: true}
	}
	b := s.limiter.begin(source)
	s.stateMu.Unlock()
	result := s.limiter.run(b, func() bool {
		return s.comparePassword(candidate, hash)
	})
	if result.OK {
		s.stateMu.Lock()
		rotated := s.version != versionBefore && s.hash != ""
		s.stateMu.Unlock()
		if rotated {
			return passwordVerifyResult{OK: false}
		}
	}
	return result
}

func validateDaemonPassword(value string) *daemonPasswordError {
	if !utf8.ValidString(value) {
		return newDaemonPasswordError(daemonPasswordErrInvalidPassword, "Password must be valid UTF-8")
	}
	if strings.TrimSpace(value) == "" {
		return newDaemonPasswordError(daemonPasswordErrInvalidPassword, "Password cannot be blank")
	}
	if utf8.RuneCountInString(value) < 8 {
		return newDaemonPasswordError(daemonPasswordErrInvalidPassword, "Password must be at least 8 characters")
	}
	if len(value) > daemonPasswordMaxUTF8Bytes {
		return newDaemonPasswordError(daemonPasswordErrInvalidPassword, "Password must be 72 bytes or fewer")
	}
	return nil
}

func (s *daemonPasswordStore) setPassword(input setDaemonPasswordInput) (daemonPasswordChange, error) {
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()

	if s.managedByEnv {
		return daemonPasswordChange{}, newDaemonPasswordError(
			daemonPasswordErrManagedByEnv,
			"Daemon password is controlled by BYSPACE_PASSWORD",
		)
	}

	if input.Password != nil {
		value := *input.Password
		if validationErr := validateDaemonPassword(value); validationErr != nil {
			return daemonPasswordChange{}, validationErr
		}
	}

	hash, versionBefore := s.snapshot()
	previousConfigured := hash != ""
	if previousConfigured && !input.IsLocalCredential {
		if input.CurrentPassword == "" {
			return daemonPasswordChange{}, newDaemonPasswordError(
				daemonPasswordErrCurrentPasswordNeeded,
				"Current password is required",
			)
		}
		verified := s.verifyFrom(input.source, input.CurrentPassword)
		if verified.Throttled {
			return daemonPasswordChange{}, newDaemonPasswordError(
				daemonPasswordErrThrottled,
				"Too many password attempts",
			)
		}
		if !verified.OK {
			return daemonPasswordChange{}, newDaemonPasswordError(
				daemonPasswordErrIncorrectPassword,
				"Current password is incorrect",
			)
		}
	}

	if input.Password == nil {
		if !previousConfigured {
			return daemonPasswordChange{PasswordConfigured: false, PreviousConfigured: false, Changed: false}, nil
		}
		s.stateMu.Lock()
		if s.version != versionBefore {
			s.stateMu.Unlock()
			return daemonPasswordChange{}, newDaemonPasswordError(
				daemonPasswordErrIncorrectPassword,
				"Daemon password changed while request was in progress",
			)
		}
		s.stateMu.Unlock()
		if s.persistHash != nil {
			if err := s.persistHash(""); err != nil {
				return daemonPasswordChange{}, err
			}
		}
		s.stateMu.Lock()
		s.hash = ""
		s.version++
		s.limiter.Reset()
		s.stateMu.Unlock()
		return daemonPasswordChange{PasswordConfigured: false, PreviousConfigured: true, Changed: true}, nil
	}

	nextHash, err := s.hashPassword(*input.Password)
	if err != nil {
		return daemonPasswordChange{}, err
	}
	s.stateMu.Lock()
	if s.version != versionBefore {
		s.stateMu.Unlock()
		return daemonPasswordChange{}, newDaemonPasswordError(
			daemonPasswordErrIncorrectPassword,
			"Daemon password changed while request was in progress",
		)
	}
	s.stateMu.Unlock()
	if s.persistHash != nil {
		if err := s.persistHash(nextHash); err != nil {
			return daemonPasswordChange{}, err
		}
	}
	s.stateMu.Lock()
	s.hash = nextHash
	s.version++
	s.limiter.Reset()
	s.stateMu.Unlock()
	return daemonPasswordChange{PasswordConfigured: true, PreviousConfigured: previousConfigured, Changed: true}, nil
}

type daemonPasswordReload struct {
	Changed            bool
	PreviousConfigured bool
	Configured         bool
}

func (s *daemonPasswordStore) reloadFromPersisted(persistedHash string) daemonPasswordReload {
	s.mutationMu.Lock()
	defer s.mutationMu.Unlock()
	return s.reloadFromPersistedLocked(persistedHash)
}

func (s *daemonPasswordStore) reloadFromPersistedLocked(persistedHash string) daemonPasswordReload {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	previousConfigured := s.hash != ""
	if s.managedByEnv {
		return daemonPasswordReload{Changed: false, PreviousConfigured: previousConfigured, Configured: previousConfigured}
	}
	normalized := normalizeDaemonPasswordHash(persistedHash)
	if normalized == s.hash {
		return daemonPasswordReload{Changed: false, PreviousConfigured: previousConfigured, Configured: previousConfigured}
	}
	s.hash = normalized
	s.version++
	s.limiter.Reset()
	return daemonPasswordReload{Changed: true, PreviousConfigured: previousConfigured, Configured: normalized != ""}
}

// initialDaemonPassword resolves the startup hash from the environment or the persisted store.
func initialDaemonPassword(st *store.Store) (hash string, managedByEnv bool, err error) {
	_, persisted, readErr := st.LoadDaemonConfigWithPassword()
	if readErr != nil {
		return "", false, readErr
	}
	if raw, present := os.LookupEnv("BYSPACE_PASSWORD"); present && raw != "" {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return "", false, fmt.Errorf("BYSPACE_PASSWORD contains only whitespace. Set a password, or unset BYSPACE_PASSWORD to run without one.")
		}
		if validationErr := validateDaemonPassword(trimmed); validationErr != nil {
			return "", false, fmt.Errorf("BYSPACE_PASSWORD: %s", validationErr.message)
		}
		hashed, hashErr := store.HashDaemonPassword(trimmed)
		if hashErr != nil {
			return "", false, fmt.Errorf("hash BYSPACE_PASSWORD: %w", hashErr)
		}
		return hashed, true, nil
	}
	return persisted, false, nil
}
