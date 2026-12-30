//go:build !windows && !linux && !darwin

package store

import "os"

// An inode by itself cannot rule out a delete followed by reuse.
func directoryIdentity(string, os.FileInfo) (string, error) {
	return "", nil
}

func codexLinkIdentity(path string, info os.FileInfo) (string, error) {
	return directoryIdentity(path, info)
}
