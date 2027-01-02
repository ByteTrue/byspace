package local

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateHomeCreation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "byspace")
	if err := Prepare(dir); err != nil {
		t.Fatal(err)
	}
	if err := Prepare(dir); err != nil {
		t.Fatal(err)
	}
	if err := MkdirPrivate(dir); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing directory: %v", err)
	}
	name := filepath.Join(dir, "regular")
	if err := os.WriteFile(name, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Prepare(name); err == nil {
		t.Fatal("accepted regular file")
	}
}
