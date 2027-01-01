package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Delay returning the real Git result until the other test client has acted.
func main() {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	dir := filepath.Dir(exe)
	path, err := os.ReadFile(filepath.Join(dir, "git-path"))
	if err != nil {
		panic(err)
	}
	cmd := exec.Command(string(path), os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if cmd.ProcessState == nil {
			panic(err)
		}
		os.Exit(cmd.ProcessState.ExitCode())
	}
	args := " " + strings.Join(os.Args[1:], " ") + " "
	var event string
	switch {
	case strings.Contains(args, " worktree remove "):
		event = "removed"
	case strings.Contains(args, " rev-parse --show-toplevel "):
		event = "inspected"
	default:
		return
	}
	if _, err := os.Stat(filepath.Join(dir, event)); err != nil {
		return
	}
	if err := os.WriteFile(filepath.Join(dir, "waiting"), nil, 0600); err != nil {
		panic(err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(filepath.Join(dir, "released")); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	os.Exit(1)
}
