package daemon

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/bcrypt"

	"github.com/ByteTrue/byspace/internal/config"
)

const passwordPath = "daemon.auth.password"

type attempts struct {
	failures, pending int
	last              time.Time
}

type limiter struct {
	mu      sync.Mutex
	work    chan struct{}
	sources map[string]*attempts
	pending int
}

// Bound bcrypt work separately from the account lock. Neither a slow source
// nor a password change can hold up existing authenticated connections.
func (l *limiter) verify(source, secret, hash string) (bool, bool) {
	l.mu.Lock()
	if l.work == nil {
		l.work = make(chan struct{}, 2)
		l.sources = make(map[string]*attempts)
	}
	if len(l.sources) >= 1024 {
		for key, s := range l.sources {
			if s.pending == 0 && time.Since(s.last) > time.Minute {
				delete(l.sources, key)
			}
		}
	}
	s := l.sources[source]
	if s == nil && len(l.sources) < 1024 {
		s = &attempts{}
		l.sources[source] = s
	}
	if s == nil || s.pending >= 2 || l.pending >= 18 {
		l.mu.Unlock()
		return false, true
	}
	if time.Since(s.last) > time.Minute {
		s.failures = 0
	}
	delay := time.Duration(0)
	if s.failures >= 3 {
		delay = min(5*time.Second, 500*time.Millisecond<<min(4, s.failures-3)) - time.Since(s.last)
	}
	s.pending++
	l.pending++
	l.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	l.work <- struct{}{}
	ok := len(secret) > 0 && len(secret) <= 72 && bcrypt.CompareHashAndPassword([]byte(hash), []byte(secret)) == nil
	<-l.work
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pending--
	s.pending--
	if ok {
		s.failures = 0
	} else {
		s.failures++
		s.last = time.Now()
	}
	return ok, false
}

func (a *access) loadPassword(l *config.Live, deployment bool) error {
	var hash string
	if v, ok := l.Value(passwordPath); ok {
		hash, _ = v.(string)
	}
	if deployment {
		if secret := os.Getenv("BYSPACE_PASSWORD"); secret != "" {
			b, err := bcrypt.GenerateFromPassword([]byte(secret), 12)
			if err != nil {
				return errors.New("invalid BYSPACE_PASSWORD length")
			}
			hash = string(b)
			a.envPassword = true
		}
	}
	// Worker startup or a reload under a.mu.
	if !a.envPassword || deployment {
		a.replacePassword(hash, nil)
	}
	return nil
}

func (a *access) replacePassword(hash string, keep *peer) int {
	if hash == a.password {
		return 0
	}
	a.password = hash
	a.db.Exec("DELETE FROM phones WHERE credential='' AND password_epoch<>?", digest(hash))
	a.revokeSchedules()
	count := 0
	for p := range a.peers {
		if !p.private && p.credential == "" && p != keep {
			p.releaseTerminal("")
			a.releaseServices(p)
			delete(a.peers, p)
			p.offer(outbound{closeCode: 4401})
			count++
			continue
		}
		a.notifyInfo(p)
	}
	if count > 0 {
		a.clientsChanged()
	}
	return count
}

func (a *access) persistPassword(hash string, keep *peer) (result, error) {
	if a.envPassword {
		return nil, errors.New("MANAGED_BY_ENV: password is managed by BYSPACE_PASSWORD")
	}
	if hash != "" {
		if _, err := bcrypt.Cost([]byte(hash)); err != nil {
			return nil, invalid
		}
	}
	if err := config.Edit(a.home, func(d config.Document) error { return d.Set(passwordPath, hash, hash == "") }); err != nil {
		return nil, err
	}
	return result{"passwordConfigured": hash != "", "disconnectedSessionCount": a.replacePassword(hash, keep)}, nil
}

func bearer(r *http.Request) string {
	auth := strings.Fields(r.Header.Get("Authorization"))
	if len(auth) == 2 && strings.EqualFold(auth[0], "Bearer") {
		return auth[1]
	}
	return ""
}

func handshakePassword(r *http.Request) (string, string) {
	secret := bearer(r)
	for _, protocol := range websocket.Subprotocols(r) {
		// COMPAT(passwordUpgrade): browser clients cannot supply an Authorization header.
		if value, ok := strings.CutPrefix(protocol, "paseo.bearer."); ok && value != "" {
			if secret == "" {
				secret = value
			}
			return secret, protocol
		}
	}
	return secret, ""
}

func sourceIP(addr string) string { host, _, _ := net.SplitHostPort(addr); return host }

func (a *access) stored(h hello) (credential, string) {
	if h.Device != nil {
		for k, c := range a.data.Credentials {
			if c.PublicKeyB64 == h.Device.PublicKeyB64 {
				c.LastUsedAt = time.Now().UTC()
				next := a.data
				next.Credentials = slices.Clone(next.Credentials)
				next.Credentials[k] = c
				if a.save(next) != nil {
					return credential{}, "unavailable"
				}
				return c, ""
			}
		}
	}
	return credential{}, ""
}

// Called with a.mu held. Re-check the credential and hash after slow work;
// a key can be admitted, replaced or revoked while verification is in flight.
func (a *access) withPassword(source, upgrade string, h hello) (credential, string) {
	hash := a.password
	if hash == "" {
		return credential{}, "auth_required"
	}
	var inHello string
	if h.Auth != nil {
		inHello = h.Auth.Password
	}
	if upgrade == "" && inHello == "" {
		return credential{}, "password_required"
	}
	first, second := upgrade, inHello
	if h.Device != nil {
		first, second = second, first
	}
	a.mu.Unlock()
	accepted := ""
	throttled := false
	for i, candidate := range []string{first, second} {
		if candidate == "" || i == 1 && candidate == first {
			continue
		}
		ok, wait := a.limiter.verify(source, candidate, hash)
		if ok {
			accepted = candidate
			break
		}
		if wait {
			throttled = true
			break
		}
	}
	a.mu.Lock()
	if c, reason := a.stored(h); c.ID != "" || reason != "" {
		return c, reason
	}
	if throttled {
		return credential{}, "throttled"
	}
	if hash != a.password || accepted == "" {
		return credential{}, "incorrect_password"
	}
	c := credential{AccountID: "owner"}
	if h.Device != nil && accepted == inHello && !h.has("keeps_host_password") {
		c = newCredential("owner", h)
		next := a.data
		next.Credentials = append(next.Credentials, c)
		if a.save(next) != nil {
			return credential{}, "unavailable"
		}
		a.changed()
	}
	return c, ""
}

// changePassword runs in the admitted connection's reader. Do not hold the
// account lock during bcrypt. Verify both the session and the password epoch
// again before committing either mutation.
func (a *access) changePassword(p *peer, r AccessRequest) (result, error) {
	caller := a.caller(p)
	if !caller.can("daemon.manage") || !caller.can("access.manage") {
		return nil, denied
	}
	if a.envPassword {
		return nil, errors.New("MANAGED_BY_ENV: password is managed by BYSPACE_PASSWORD")
	}
	if len(r.Password) == 0 {
		return nil, invalid
	}
	var value *string
	if json.Unmarshal(r.Password, &value) != nil {
		return nil, invalid
	}
	if value != nil && (len(*value) < 1 || len(*value) > 72) {
		return nil, errors.New("INVALID_PASSWORD: expected 1 to 72 UTF-8 bytes")
	}
	current := a.password
	if current != "" && r.CurrentPassword == "" {
		return nil, errors.New("CURRENT_PASSWORD_REQUIRED: supply the current host password")
	}
	a.mu.Unlock()
	valid, throttled := true, false
	if current != "" {
		valid, throttled = a.limiter.verify(sourceIP(p.ws.RemoteAddr().String()), r.CurrentPassword, current)
	}
	var hash []byte
	var err error
	if value != nil && valid {
		hash, err = bcrypt.GenerateFromPassword([]byte(*value), 12)
	}
	a.mu.Lock()
	if !a.peers[p] {
		return nil, denied
	}
	caller = a.caller(p)
	if !caller.can("daemon.manage") || !caller.can("access.manage") {
		return nil, denied
	}
	if throttled {
		return nil, errors.New("TOO_MANY_ATTEMPTS: try again later")
	}
	if err != nil || !valid || current != a.password {
		return nil, errors.New("INCORRECT_PASSWORD: current password is incorrect or changed")
	}
	old := a.data
	var enrolled any
	if !p.private && value == nil && current != "" && p.credential == "" {
		conflict := errors.New("WOULD_LOCK_OUT_CALLER: a saved sign-in is required before removing the password")
		if p.proven == nil {
			return nil, conflict
		}
		for _, c := range a.data.Credentials {
			if c.PublicKeyB64 == p.proven.PublicKeyB64 {
				if c.AccountID != p.account {
					return nil, conflict
				}
				p.credential = c.ID
				break
			}
		}
		if p.credential == "" {
			next := a.data
			next.Credentials = append(next.Credentials, *p.proven)
			if err := a.save(next); err != nil {
				return nil, err
			}
			enrolled = p.proven.ID
			p.credential = p.proven.ID
		}
	}
	data, err := a.persistPassword(string(hash), p)
	if err != nil {
		if enrolled != nil {
			if rollback := a.save(old); rollback != nil {
				return nil, rollback
			}
			p.credential = ""
		}
		return nil, err
	}
	data["enrolledCredentialId"] = enrolled
	return data, nil
}
