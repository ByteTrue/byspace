//go:build !windows

package daemon

// Match the upstream private SQLite store on Unix (owner-only data directory and database).
func protectProviderValue(value []byte) ([]byte, error)   { return value, nil }
func unprotectProviderValue(value []byte) ([]byte, error) { return value, nil }
