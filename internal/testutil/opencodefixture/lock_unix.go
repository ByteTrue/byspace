//go:build !windows

package opencodefixture

import "os"

func hold(path string) func() {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		os.Exit(35)
	}
	writeFile(path + ".ready")
	return func() { _ = file.Close() }
}
