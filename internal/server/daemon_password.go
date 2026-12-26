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
	mu                  sync.Mutex
	maxConcurrent       int
	maxQueued           int
	freeFailures        int
	baseBackoffMs       int64
	maxBackoffMs        int64
	resetWindowMs       int64
	now                 func() int64
	sleep               func(int64)
	inFlight            int
	queue               []chan struct{}
	consecutiveFailures int
	lastFailureAt       int64
	nextSlotAt          int64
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
	sleep := options.sleep
	if sleep == nil {
		sleep = func(ms int64) { time.Sleep(time.Duration(ms) * time.Millisecond) }
	}
	return &passwordAttemptLimiter{
		maxConcurrent: maxConcurrent,
		maxQueued:     maxQueued,
		freeFailures:  freeFailures,
		baseBackoffMs: baseBackoffMs,
		maxBackoffMs:  maxBackoffMs,
		resetWindowMs: resetWindowMs,
		now:           now,
		sleep:         sleep,
	}
}

func (l *passwordAttemptLimiter) resetLocked() {
	l.consecutiveFailures = 0
	l.lastFailureAt = 0
	l.nextSlotAt = 0
}

func (l *passwordAttemptLimiter) Reset() {
	l.mu.Lock()
	l.resetLocked()
	l.mu.Unlock()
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

func (l *passwordAttemptLimiter) reservePacingDelayMs() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	current := l.now()
	if l.consecutiveFailures > 0 && current-l.lastFailureAt >= l.resetWindowMs {
		l.resetLocked()
		return 0
	}
	if l.nextSlotAt <= current {
		return 0
	}
	waitMs := l.nextSlotAt - current
	spacing := l.computeBackoffMs(l.consecutiveFailures)
	if spacing > 0 {
		l.nextSlotAt += spacing
	}
	return waitMs
}

func (l *passwordAttemptLimiter) recordFailure() {
	l.mu.Lock()
	defer l.mu.Unlock()
	current := l.now()
	if l.consecutiveFailures > 0 && current-l.lastFailureAt >= l.resetWindowMs {
		l.consecutiveFailures = 0
	}
	l.consecutiveFailures++
	l.lastFailureAt = current
	backoffMs := l.computeBackoffMs(l.consecutiveFailures)
	if backoffMs > 0 {
		if next := current + backoffMs; next > l.nextSlotAt {
			l.nextSlotAt = next
		}
	}
}

func (l *passwordAttemptLimiter) releaseSlot() {
	l.mu.Lock()
	if len(l.queue) > 0 {
		next := l.queue[0]
		l.queue = l.queue[1:]
		l.mu.Unlock()
		close(next)
		return
	}
	if l.inFlight > 0 {
		l.inFlight--
	}
	l.mu.Unlock()
}

// Run bounds concurrent bcrypt work and paces failed attempts. A full queue fails fast as throttled.
func (l *passwordAttemptLimiter) Run(verify func() bool) passwordVerifyResult {
	l.mu.Lock()
	if l.inFlight >= l.maxConcurrent {
		if len(l.queue) >= l.maxQueued {
			l.mu.Unlock()
			return passwordVerifyResult{OK: false, Throttled: true}
		}
		wait := make(chan struct{})
		l.queue = append(l.queue, wait)
		l.mu.Unlock()
		<-wait
	} else {
		l.inFlight++
		l.mu.Unlock()
	}
	defer l.releaseSlot()

	if waitMs := l.reservePacingDelayMs(); waitMs > 0 {
		l.sleep(waitMs)
	}
	if verify() {
		l.mu.Lock()
		l.resetLocked()
		l.mu.Unlock()
		return passwordVerifyResult{OK: true, Throttled: false}
	}
	l.recordFailure()
	return passwordVerifyResult{OK: false, Throttled: false}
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
	hash, versionBefore := s.snapshot()
	if hash == "" {
		return passwordVerifyResult{OK: true}
	}
	result := s.limiter.Run(func() bool {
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
		verified := s.verify(input.CurrentPassword)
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
	return normalizeDaemonPasswordHash(st.DaemonPasswordHash()), false, nil
}
