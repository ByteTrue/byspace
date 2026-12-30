//go:build !linux && !darwin && !windows

package terminal

func peerCredentials(int, int) bool { return false }
