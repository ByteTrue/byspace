//go:build !darwin

package terminal

// readMacLoginShell is only meaningful on macOS.
func readMacLoginShell() string { return "" }
