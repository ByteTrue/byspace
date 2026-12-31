//go:build !windows

package daemon

func installedFileVersion(id, path string) string { return "" }
