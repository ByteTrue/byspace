//go:build !windows

package proc

// VisibleDesktop reports whether this process can draw on a desktop. Only Windows has a window
// station to ask; everywhere else the platform's own detection answers.
func VisibleDesktop() bool { return true }
