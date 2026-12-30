package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Advance just this ticket's expiry without sleeping or changing the daemon clock.
func TestScopedDownloadExpired(t *testing.T) {
	f := newSessionScopeFixture(t)
	if err := os.WriteFile(filepath.Join(f.dirA, "entry"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	url := f.downloadURL(t, "entry")
	_, token, _ := strings.Cut(url, "?token=")
	f.srv.mu.Lock()
	entry := f.srv.downloadTokens[token]
	entry.expiresAt = time.Now().Add(-time.Second)
	f.srv.downloadTokens[token] = entry
	f.srv.mu.Unlock()
	requireDownloadDenied(t, url)
}
