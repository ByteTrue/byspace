package store

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// CredentialPresence is the complete public view. The revision is random even
// for a replacement with identical bytes. Clear keeps a revision tombstone.
type CredentialPresence struct {
	Generation string `json:"generation"`
	Revision   string `json:"revision"`
	Present    bool   `json:"present"`
}

const credentialFile = ".instance-credential"

var errCredential = errors.New("provider credential unavailable")
var errCredentialChanged = errors.New("provider credential changed; check again")

func validCredential(value string) bool {
	return len(value) <= 4096 && utf8.ValidString(value) && strings.TrimSpace(value) != "" && !strings.ContainsAny(value, "\x00\r\n")
}

// The checksum detects torn or corrupt state. Filesystem ownership and the
// instance lease are the authority. An unreadable file is never an empty value.
func readCredential(dir, generation string) (CredentialPresence, string, error) {
	path := filepath.Join(dir, credentialFile)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return CredentialPresence{Generation: generation, Revision: "empty"}, "", nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
		return CredentialPresence{}, "", errCredential
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) < sha256.Size {
		return CredentialPresence{}, "", errCredential
	}
	body := data[sha256.Size:]
	sum := sha256.Sum256(body)
	parts := bytes.SplitN(body, []byte{'\n'}, 3)
	if !bytes.Equal(sum[:], data[:sha256.Size]) || len(parts) != 3 || string(parts[0]) != generation || !instanceToken.Match(parts[1]) {
		return CredentialPresence{}, "", errCredential
	}
	value := string(parts[2])
	if value != "" && !validCredential(value) {
		return CredentialPresence{}, "", errCredential
	}
	return CredentialPresence{Generation: generation, Revision: string(parts[1]), Present: value != ""}, value, nil
}

func (p ProviderInstance) CredentialPresence() (CredentialPresence, error) {
	var state CredentialPresence
	err := p.WithDirectory(func(dir string) error {
		var err error
		state, _, err = readCredential(dir, p.generation)
		return err
	})
	return state, err
}

// ChangeCredential is an explicit operation. nil means clear. Omitted fields
// must never call it. Revalidate admission after waiting for the home lock.
func (p ProviderInstance) ChangeCredential(before CredentialPresence, value *string, allowed func() bool) (CredentialPresence, error) {
	var state CredentialPresence
	var input string
	if value != nil {
		input = *value
		if !validCredential(input) {
			return state, errors.New("invalid provider credential")
		}
	}
	err := p.WithDirectory(func(dir string) error {
		current, _, err := readCredential(dir, p.generation)
		if err != nil {
			return err
		}
		if current != before {
			return errCredentialChanged
		}
		revision := rand.Text()
		body := []byte(p.generation + "\n" + revision + "\n" + input)
		sum := sha256.Sum256(body)
		if allowed == nil || !allowed() {
			return errCredential
		}
		if err := p.store.writeAtomic(filepath.Join(dir, credentialFile), append(sum[:], body...), 0600); err != nil {
			return errCredential
		}
		state = CredentialPresence{Generation: p.generation, Revision: revision, Present: value != nil}
		return nil
	})
	return state, err
}

func retireCredential(dir, generation string) {
	state, _, err := readCredential(dir, generation)
	if err == nil && state.Revision != "empty" {
		_ = os.Remove(filepath.Join(dir, credentialFile))
	}
}

// ApplyCredential supplies the private value only to the final environment
// builder. Never retain it in a config, cache key, or operation result. The
// callback runs under the home lock and must not reenter the store or spawn.
func (p ProviderInstance) ApplyCredential(expected CredentialPresence, required bool, apply func(string)) error {
	return p.WithDirectory(func(dir string) error {
		state, value, err := readCredential(dir, p.generation)
		if err != nil {
			return errCredential
		}
		if state != expected {
			return errCredentialChanged
		}
		if !state.Present {
			if required {
				return errors.New("configure the required provider setting before continuing")
			}
			return nil
		}
		apply(value)
		return nil
	})
}
