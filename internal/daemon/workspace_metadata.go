package daemon

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// Metadata order is significant at the search cutoff. Keep the JSON object
// through create and patch, including the order of nested values.
type metadataObject json.RawMessage

func (m metadataObject) MarshalJSON() ([]byte, error) {
	return json.RawMessage(m).MarshalJSON()
}

func (m *metadataObject) UnmarshalJSON(b []byte) error {
	var check result
	if err := json.Unmarshal(b, &check); err != nil {
		return err
	}
	if check == nil {
		*m = nil
		return nil
	}
	*m = append((*m)[:0], b...)
	return nil
}

func (d *directoryTx) storedMetadata(id string) (json.RawMessage, error) {
	var raw []byte
	err := d.QueryRow("SELECT json_extract(descriptor,'$.metadata') FROM workspaces WHERE id=?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return raw, err
}

// JavaScript enumerates integer index keys first, then other keys in
// insertion order. Replacing a value does not move its key.
func metadataMembers(b json.RawMessage) ([]string, map[string]json.RawMessage) {
	values := map[string]json.RawMessage{}
	var keys []string
	if len(b) == 0 || b[0] != '{' {
		return keys, values
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.Token()
	var indices []int64
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			break
		}
		key := token.(string)
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			break
		}
		if _, ok := values[key]; !ok {
			if i, e := strconv.ParseUint(key, 10, 32); e == nil && i < 4294967295 && strconv.FormatUint(i, 10) == key {
				indices = append(indices, int64(i))
			} else {
				keys = append(keys, key)
			}
		}
		values[key] = value
	}
	if len(indices) > 0 {
		slices.Sort(indices)
		prefix := make([]string, len(indices))
		for i, n := range indices {
			prefix[i] = strconv.FormatInt(n, 10)
		}
		keys = append(prefix, keys...)
	}
	return keys, values
}

func patchMetadata(base, patch json.RawMessage) json.RawMessage {
	keys, values := metadataMembers(base)
	updates, next := metadataMembers(patch)
	for _, k := range updates {
		if string(next[k]) == "null" {
			delete(values, k)
			continue
		}
		if _, exists := values[k]; !exists {
			keys = append(keys, k)
		}
		values[k] = next[k]
	}
	var b bytes.Buffer
	b.WriteByte('{')
	for _, k := range keys {
		value, exists := values[k]
		if !exists {
			continue
		}
		if b.Len() > 1 {
			b.WriteByte(',')
		}
		name, _ := json.Marshal(k)
		b.Write(name)
		b.WriteByte(':')
		b.Write(value)
	}
	b.WriteByte('}')
	return b.Bytes()
}

func metadataSearchFields(raw json.RawMessage) []string {
	var fields []string
	const limit = 64
	var collect func(json.RawMessage, int)
	collect = func(value json.RawMessage, depth int) {
		if len(fields) >= limit || len(value) == 0 {
			return
		}
		switch value[0] {
		case '{':
			if depth >= 2 {
				return
			}
			keys, items := metadataMembers(value)
			for _, key := range keys {
				if len(fields) == limit {
					break
				}
				collect(items[key], depth+1)
			}
		case '[':
			if depth >= 2 {
				return
			}
			dec := json.NewDecoder(bytes.NewReader(value))
			dec.Token()
			for len(fields) < limit && dec.More() {
				var child json.RawMessage
				if dec.Decode(&child) != nil {
					break
				}
				collect(child, depth+1)
			}
		case 'n':
			return
		default:
			var scalar any
			if json.Unmarshal(value, &scalar) != nil {
				return
			}
			text, ok := scalar.(string)
			if !ok {
				b, _ := json.Marshal(scalar)
				text = string(b)
			}
			if text = strings.TrimSpace(text); text != "" {
				fields = append(fields, text)
			}
		}
	}
	keys, items := metadataMembers(raw)
	collect(items["issues"], 0)
	for _, key := range keys {
		if len(fields) == limit {
			break
		}
		if key != "issues" {
			collect(items[key], 0)
		}
	}
	return fields
}
