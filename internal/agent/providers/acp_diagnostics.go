package providers

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
)

const acpDiagnosticLimit = 4096

// Native stderr is untrusted. Sanitize complete lines before retaining a bounded
// tail so truncation cannot detach a secret value from its identifying key.
type acpDiagnostics struct {
	mu        sync.Mutex
	line      string
	tail      string
	oversized bool
	secrets   []string
}

func newACPDiagnostics(env []string) *acpDiagnostics {
	d := &acpDiagnostics{}
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if ok && value != "" && acpSensitiveDiagnostic(key) {
			d.secrets = append(d.secrets, value)
		}
	}
	return d
}

func acpSensitiveDiagnostic(text string) bool {
	lower := strings.ToLower(text)
	for _, word := range []string{"token", "secret", "password", "passwd", "api_key", "apikey", "api-key", "authorization", "credential", "cookie", "private_key"} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

func (d *acpDiagnostics) sanitize(line string) string {
	for _, secret := range d.secrets {
		line = strings.ReplaceAll(line, secret, "[redacted]")
	}
	if acpSensitiveDiagnostic(line) || strings.Contains(line, "://") {
		return "[redacted sensitive diagnostic]"
	}
	line = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, line)
	return strings.TrimSpace(line)
}

func (d *acpDiagnostics) appendLine() {
	line := d.sanitize(d.line)
	if d.oversized {
		line = "[omitted oversized diagnostic line]"
	}
	if line != "" {
		d.tail += "\n" + line
	}
	if len(d.tail) > acpDiagnosticLimit {
		d.tail = d.tail[len(d.tail)-acpDiagnosticLimit:]
	}
	d.line = ""
	d.oversized = false
}

func (d *acpDiagnostics) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		end := bytes.IndexByte(p, '\n')
		part := p
		if end >= 0 {
			part = p[:end]
		}
		if !d.oversized {
			if len(d.line)+len(part) > acpDiagnosticLimit {
				d.line = ""
				d.oversized = true
			} else {
				d.line += string(part)
			}
		}
		if end < 0 {
			break
		}
		d.appendLine()
		p = p[end+1:]
	}
	return n, nil
}

func (d *acpDiagnostics) summary() string {
	if d == nil {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	tail := d.tail
	if d.line != "" {
		tail += "\n" + d.sanitize(d.line)
	}
	if d.oversized {
		tail += "\n[omitted oversized diagnostic line]"
	}
	if len(tail) > acpDiagnosticLimit {
		tail = tail[len(tail)-acpDiagnosticLimit:]
	}
	return strings.TrimSpace(tail)
}

type acpDiagnosticError struct {
	cause   error
	message string
}

func (e *acpDiagnosticError) Error() string { return e.message }
func (e *acpDiagnosticError) Unwrap() error { return e.cause }

func (s *ACPSession) withDiagnostics(err error) error {
	if s.diagnostics == nil {
		return err
	}
	// Preserve errors.Is for caller cancellation while hiding native secret text.
	d := newACPDiagnostics(nil)
	d.secrets = s.diagnostics.secrets
	_, _ = d.Write([]byte(err.Error()))
	message := d.summary()
	if detail := s.diagnostics.summary(); detail != "" && !strings.Contains(message, "; stderr:") {
		// Keep the causal error at the front and the most recent stderr at the end.
		if len(message) > 1024 {
			message = message[:1024]
		}
		if len(detail) > acpDiagnosticLimit-1040 {
			detail = detail[len(detail)-(acpDiagnosticLimit-1040):]
		}
		message += "; stderr: " + detail
	}
	return &acpDiagnosticError{cause: err, message: message}
}

func (s *ACPSession) waitForProcess() {
	var err error
	if s.process != nil {
		err = s.process.Wait()
	} else if s.cmd != nil {
		err = s.cmd.Wait()
	}
	s.mu.Lock()
	s.processErr = err
	s.mu.Unlock()
	close(s.waitDone)
}

func (s *ACPSession) processExitError(streamErr error) error {
	message := "acp connection closed before process exit"
	if s.waitDone != nil {
		select {
		case <-s.waitDone:
			s.mu.Lock()
			err := s.processErr
			s.mu.Unlock()
			if err != nil {
				message = fmt.Sprintf("acp process exited: %v", err)
			} else {
				message = "acp process exited (exit status 0)"
			}
		case <-time.After(100 * time.Millisecond):
		}
	}
	err := errors.New(message)
	if streamErr != nil {
		err = fmt.Errorf("%s: %w", message, streamErr)
	}
	return s.withDiagnostics(err)
}
