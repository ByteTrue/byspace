package home

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// ReadJSONFile decodes the JSON file at path after stripping an optional UTF-8 BOM.
// A missing file returns the underlying os error so callers can distinguish absence from damage.
func ReadJSONFile(path string, value any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(bytes.TrimPrefix(raw, utf8BOM), value); err != nil {
		return fmt.Errorf("parse %s: %w", filepath.Base(path), err)
	}
	return nil
}

// EncodeJSON returns the canonical home JSON record encoding: two-space indented JSON with a
// trailing newline. Rollback snapshots use the same bytes as WriteJSONFile.
func EncodeJSON(value any) ([]byte, error) {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

// WriteJSONFile atomically writes value as canonical home JSON with perm.
func WriteJSONFile(path string, value any, perm os.FileMode) error {
	encoded, err := EncodeJSON(value)
	if err != nil {
		return fmt.Errorf("encode %s: %w", filepath.Base(path), err)
	}
	return WriteAtomic(path, encoded, perm)
}
