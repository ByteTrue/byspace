// Package config owns BySpace's per-installation configuration.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ByteTrue/byspace/internal/local"
)

const DefaultListen = "127.0.0.1:6867"

type Document map[string]any

func Read(home string) (Document, error) {
	name := filepath.Join(home, "config.json")
	if info, err := os.Lstat(name); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular configuration file: %s", name)
	}
	b, err := os.ReadFile(name)
	if errors.Is(err, os.ErrNotExist) {
		return Document{"version": float64(1), "daemon": map[string]any{"relay": map[string]any{"enabled": false}}}, nil
	}
	if err != nil {
		return nil, err
	}
	var d Document
	if err := json.Unmarshal(bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf}), &d); err != nil || d == nil {
		return nil, fmt.Errorf("Invalid JSON in %s", name)
	}
	if err := d.validate(); err != nil {
		return nil, fmt.Errorf("Invalid configuration in %s: %w", name, err)
	}
	return d, nil
}

func (d Document) Get(key string) (any, bool) {
	var v any = map[string]any(d)
	var ok bool
	if key == "" {
		return v, true
	}
	for _, part := range strings.Split(key, ".") {
		object, _ := v.(map[string]any)
		if v, ok = object[part]; !ok {
			return nil, false
		}
	}
	return v, true
}

func (d Document) Listen() string {
	if v, ok := d.Get("daemon.listen"); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return DefaultListen
}

var sensitive = regexp.MustCompile("(?i)password|(?:api|private|access)[_-]?key|token|secret|authorization|credential|environment|^env$")

func Redact(key string, value any) any {
	if sensitive.MatchString(key) {
		return "[redacted]"
	}
	switch v := value.(type) {
	case map[string]any:
		result := map[string]any{}
		for k, item := range v {
			result[k] = Redact(k, item)
		}
		return result
	case []any:
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = Redact("", item)
		}
		return result
	}
	return value
}

// Edit serializes read-modify-write transactions between independent CLI invocations.
func Edit(home string, edit func(Document) error) error {
	if err := local.Prepare(home); err != nil {
		return err
	}
	lock, err := local.Lock(home, "config.lock", true)
	if err != nil {
		return err
	}
	defer lock.Close()
	d, err := Read(home)
	if err != nil {
		return err
	}
	if err = edit(d); err != nil {
		return err
	}
	if err = d.validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(home, ".config-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(home, "config.json"))
}

func (d Document) Set(key string, value any, unset bool) error {
	fields := strings.Split(key, ".")
	current := map[string]any(d)
	for i, k := range fields {
		if k == "" || k == "__proto__" || k == "constructor" || k == "prototype" {
			return errors.New("invalid configuration path")
		}
		if i == len(fields)-1 {
			if unset {
				delete(current, k)
			} else {
				current[k] = value
			}
			return nil
		}
		if _, exists := current[k]; !exists {
			if unset {
				return nil
			}
			current[k] = map[string]any{}
		}
		child, ok := current[k].(map[string]any)
		if !ok {
			return fmt.Errorf("invalid configuration path %s", key)
		}
		current = child
	}
	return nil
}

// Ensure creates the opt-in defaults exactly once. Older configuration files
// without a relay setting retain their own original fallback semantics.
func Ensure(home string) error {
	if err := local.Prepare(home); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(home, "config.json")); os.IsNotExist(err) {
		if err := Edit(home, func(d Document) error { return nil }); err != nil {
			return err
		}
	}
	d, err := Read(home)
	if err != nil {
		return err
	}
	return d.runnable()
}
