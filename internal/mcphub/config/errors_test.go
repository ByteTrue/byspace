package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAndUpdateFailuresCarryTheirKind(t *testing.T) {
	malformed := t.TempDir()
	if err := os.WriteFile(filepath.Join(malformed, FileName), []byte(`{"version":1`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(malformed); FailureKindOf(err) != FailureUnreadable {
		t.Errorf("Load of a malformed file = %v, kind %q", err, FailureKindOf(err))
	}
	if _, err := Update(malformed, func(*Config) error { return nil }); FailureKindOf(err) != FailureUnreadable {
		t.Errorf("Update of a malformed file = %v, kind %q", err, FailureKindOf(err))
	}

	home := t.TempDir()
	refused := errors.New("refused")
	if _, err := Update(home, func(*Config) error { return refused }); FailureKindOf(err) != FailureRejected || !errors.Is(err, refused) {
		t.Errorf("Update with a refused change = %v, kind %q", err, FailureKindOf(err))
	}
	if _, err := Update(home, func(cfg *Config) error {
		cfg.Image.OutputDir = "relative"
		return nil
	}); FailureKindOf(err) != FailureRejected {
		t.Errorf("Update with an invalid result = %v, kind %q", err, FailureKindOf(err))
	}
	if FailureKindOf(errors.New("other")) != "" {
		t.Error("an unrelated error has a kind")
	}
}
