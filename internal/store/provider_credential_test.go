package store

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/home/backup"
)

func TestInstanceCredentialRestartAndClear(t *testing.T) {
	dir := t.TempDir()
	st := New(dir)
	configureInstance(t, st, "work", "acp")
	owner, _ := instancePath(t, st, "work")
	before, err := owner.CredentialPresence()
	if err != nil || before.Present || before.Generation != owner.Generation() {
		t.Fatal("wrong initial presence")
	}
	value := rand.Text()
	saved, err := owner.ChangeCredential(before, &value, func() bool { return true })
	if err != nil || !saved.Present || saved.Revision == before.Revision {
		t.Fatal("save not confirmed")
	}
	reopened, _ := instancePath(t, New(dir), "work")
	if state, err := reopened.CredentialPresence(); err != nil || state != saved {
		t.Fatal("lost presence on restart")
	}
	cleared, err := reopened.ChangeCredential(saved, nil, func() bool { return true })
	if err != nil || cleared.Present || cleared.Revision == saved.Revision {
		t.Fatal("clear not confirmed")
	}
	if _, err := owner.ChangeCredential(saved, &value, func() bool { return true }); err == nil {
		t.Fatal("replayed stale write")
	}
}

func TestInstanceCredentialRetirementDoesNotRestoreOrEraseHistory(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	configureInstance(t, st, "work", "acp")
	owner, dir := instancePath(t, st, "work")
	state, err := owner.CredentialPresence()
	if err != nil {
		t.Fatal(err)
	}
	value := rand.Text()
	saved, err := owner.ChangeCredential(state, &value, func() bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	history := filepath.Join(dir, "history")
	if err := os.WriteFile(history, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDaemonConfig(map[string]any{"removeProviders": []string{"work"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".instance-credential")); !os.IsNotExist(err) {
		t.Error("retired secret remained")
	}
	if data, err := os.ReadFile(history); err != nil || string(data) != "keep" {
		t.Fatal("history edited")
	}
	configureInstance(t, st, "work", "acp")
	replacement, _ := instancePath(t, New(home), "work")
	if state, err := replacement.CredentialPresence(); err != nil || state.Present {
		t.Fatal("restored retired secret")
	}
	if _, err := replacement.ChangeCredential(saved, nil, func() bool { return true }); err == nil {
		t.Fatal("old generation targeted replacement")
	}
	if _, err := owner.CredentialPresence(); err == nil {
		t.Fatal("retired owner retained access")
	}
}

func TestInstanceCredentialDamageAndFailedWrite(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	configureInstance(t, st, "work", "acp")
	owner, dir := instancePath(t, st, "work")
	state, err := owner.CredentialPresence()
	if err != nil {
		t.Fatal(err)
	}
	first, next := rand.Text(), rand.Text()
	allowed := func() bool { return true }
	saved, err := owner.ChangeCredential(state, &first, allowed)
	if err != nil {
		t.Fatal(err)
	}
	st.core.writeFile = func(string, []byte, os.FileMode) error { return errors.New(next) }
	if _, err := owner.ChangeCredential(saved, &next, allowed); err == nil || strings.Contains(err.Error(), next) {
		t.Fatal("failed write acknowledged or disclosed input")
	}
	st.core.writeFile = nil
	if now, err := owner.CredentialPresence(); err != nil || now != saved {
		t.Fatal("failed replacement lost state")
	}
	file := filepath.Join(dir, ".instance-credential")
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, original[:len(original)-1], 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.CredentialPresence(); err == nil {
		t.Fatal("corrupt state looked available")
	}
	if _, err := owner.ChangeCredential(saved, &next, allowed); err == nil {
		t.Fatal("silently overwrote corrupt state")
	}
	if err := os.WriteFile(file, original, 0600); err != nil {
		t.Fatal(err)
	}
	if state, err := owner.CredentialPresence(); err != nil || state != saved {
		t.Fatal("repaired state unavailable")
	}
	if _, err := owner.ChangeCredential(saved, nil, func() bool { return false }); err == nil {
		t.Fatal("revoked operation cleared state")
	}
	if _, err := owner.ChangeCredential(saved, nil, allowed); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(file); err != nil || bytes.Contains(data, []byte(first)) {
		t.Fatal("clear retained input")
	}
}

func TestInstanceCredentialAbsentFromBackupAndConfig(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	configureInstance(t, st, "work", "acp")
	owner, _ := instancePath(t, st, "work")
	state, err := owner.CredentialPresence()
	if err != nil {
		t.Fatal(err)
	}
	input := rand.Text()
	saved, err := owner.ChangeCredential(state, &input, func() bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	view, err := json.Marshal([]any{saved, st.LoadDaemonConfig()})
	if err != nil || bytes.Contains(view, []byte(input)) {
		t.Fatal("presence or config disclosed credential")
	}
	path, created, err := backup.Snapshot(home)
	if err != nil || !created {
		t.Fatal("backup missing")
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil || !bytes.Contains(data, []byte("config.json")) || bytes.Contains(data, []byte(input)) {
		t.Fatal("backup failed privacy check")
	}
}

func TestInstanceCredentialConcurrentReplacementAndIsolation(t *testing.T) {
	home := t.TempDir()
	first, second := New(home), New(t.TempDir())
	for _, st := range []*Store{first, second} {
		configureInstance(t, st, "work", "acp")
		configureInstance(t, st, "peer", "acp")
	}
	owner, _ := instancePath(t, first, "work")
	concurrent, _ := instancePath(t, New(home), "work")
	before, err := owner.CredentialPresence()
	if err != nil {
		t.Fatal(err)
	}
	allowed := func() bool { return true }
	for _, invalid := range []string{"", " ", "\r", "a\nb", "value\x00", strings.Repeat("a", 4097)} {
		if _, err := owner.ChangeCredential(before, &invalid, allowed); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
	start := make(chan struct{})
	done := make(chan bool, 2)
	for _, instance := range []ProviderInstance{owner, concurrent} {
		go func() {
			<-start
			value := rand.Text()
			_, err := instance.ChangeCredential(before, &value, allowed)
			done <- err == nil
		}()
	}
	close(start)
	if a, b := <-done, <-done; a == b {
		t.Fatal("exactly one client must commit")
	}
	saved, err := owner.CredentialPresence()
	if err != nil || !saved.Present {
		t.Fatal("replacement unavailable")
	}
	peer, _ := instancePath(t, first, "peer")
	other, _ := instancePath(t, second, "work")
	for _, sibling := range []ProviderInstance{peer, other} {
		if state, err := sibling.CredentialPresence(); err != nil || state.Present {
			t.Fatal("secret crossed an owner boundary")
		}
		if _, err := sibling.ChangeCredential(saved, nil, allowed); err == nil {
			t.Fatal("foreign mutation accepted")
		}
	}
}

func TestDamagedConfigBlocksProviderAndProfileTransactions(t *testing.T) {
	dir := t.TempDir()
	st := New(dir)
	configureInstance(t, st, "work", "acp")
	owner, _ := instancePath(t, st, "work")
	state, err := owner.CredentialPresence()
	if err != nil {
		t.Fatal(err)
	}
	_, revision, err := st.LoadProviderEditConfig()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.json")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var disk map[string]any
	if err := json.Unmarshal(original, &disk); err != nil {
		t.Fatal(err)
	}
	// Preserve both the instance proof and editor revision. Only auth is invalid.
	disk["auth"] = map[string]any{"password": false}
	damaged, err := json.Marshal(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, damaged, 0600); err != nil {
		t.Fatal(err)
	}
	requireAuthError := func(err error) {
		t.Helper()
		if !errors.Is(err, ConfigReadError("auth")) {
			t.Fatal("expected checked auth refusal")
		}
	}
	_, _, err = st.LoadProviderEditConfig()
	requireAuthError(err)
	_, err = st.ProviderInstance("work")
	requireAuthError(err)
	value := rand.Text()
	if _, err := owner.ChangeCredential(state, &value, func() bool { return true }); err == nil {
		t.Fatal("existing handle wrote through damaged config")
	}
	requireAuthError(st.SaveProviderEdit(map[string]any{"removeProviders": []string{"work"}}, revision, ""))
	requireAuthError(st.SaveAgentProfiles([]any{}, []any{map[string]any{"id": "one"}}))
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, damaged) {
		t.Fatal("damaged config changed")
	}
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if current, err := owner.CredentialPresence(); err != nil || current != state {
		t.Fatal("refused edit changed the credential")
	}
	if err := st.SaveAgentProfiles([]any{}, []any{map[string]any{"id": "one"}}); err != nil {
		t.Fatal(err)
	}
}
