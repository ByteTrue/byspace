// Offline SSH failure fixture. Never contacts a host or reads an SSH profile.
package main

import (
	"fmt"
	"os"
	"slices"
)

func main() {
	args := os.Args[1:]
	if len(args) < 3 || !slices.Equal(args[len(args)-3:], []string{"-W", "127.0.0.1:6867", "test-box"}) {
		os.Exit(2)
	}
	fmt.Fprintln(os.Stderr, os.Getenv("BYSPACE_TEST_SSH_ERROR"))
	os.Exit(255)
}
