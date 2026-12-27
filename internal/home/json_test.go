package home

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadJSONFileStripsBOMAndDistinguishesMissingAndMalformed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "record.json")
	body := `{"name":"value"}` + "\n"
	if err := os.WriteFile(path, append([]byte{0xEF, 0xBB, 0xBF}, []byte(body)...), 0o600); err != nil {
		t.Fatal(err)
	}

	var got map[string]string
	if err := ReadJSONFile(path, &got); err != nil {
		t.Fatalf("read BOM-prefixed JSON: %v", err)
	}
	if got["name"] != "value" {
		t.Fatalf("decoded = %#v, want name=value", got)
	}

	var missing map[string]string
	if err := ReadJSONFile(filepath.Join(dir, "missing.json"), &missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file error = %v, want os.ErrNotExist", err)
	}

	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ReadJSONFile(path, &got); err == nil || !strings.Contains(err.Error(), "parse record.json") {
		t.Fatalf("malformed file error = %v, want parse diagnostic", err)
	}
}

func TestWriteJSONFileIsPrettyAtomicAndPropagatesFailures(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "record.json")
	if err := WriteJSONFile(path, map[string]any{"name": "value", "count": 2}, 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"count\": 2,\n  \"name\": \"value\"\n}\n"
	if string(raw) != want {
		t.Fatalf("written JSON = %q, want %q", raw, want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".tmp-") {
			t.Fatalf("WriteJSONFile left temp file behind: %s", entry.Name())
		}
	}

	if err := WriteJSONFile(filepath.Join(dir, "bad.json"), make(chan int), 0o600); err == nil {
		t.Fatal("encoding an unsupported value succeeded")
	}
	blocked := filepath.Join(dir, "blocked.json")
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteJSONFile(blocked, map[string]any{"x": 1}, 0o600); err == nil {
		t.Fatal("writing over a directory succeeded")
	}
}
