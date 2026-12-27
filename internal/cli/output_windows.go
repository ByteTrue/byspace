//go:build windows

package cli

// terminalColumns has no stty on Windows; COLUMNS still supplies an explicit width.
func terminalColumns() int { return 0 }
