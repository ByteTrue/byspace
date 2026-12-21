package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// A real executable boundary for CLI health tests, never a provider runtime.
func main() {
	executable, err := os.Executable()
	if err != nil {
		panic(err)
	}
	log, err := os.OpenFile(filepath.Join(filepath.Dir(executable), "invocations.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	if err := json.NewEncoder(log).Encode(os.Args); err != nil {
		panic(err)
	}
	if err := log.Close(); err != nil {
		panic(err)
	}
	if len(os.Args) != 2 || os.Args[1] != "--version" {
		os.Exit(90)
	}
	data, err := os.ReadFile(executable + ".json")
	if err != nil {
		panic(err)
	}
	var response struct {
		Stdout   string
		Stderr   string
		ExitCode int
	}
	if err := json.Unmarshal(data, &response); err != nil {
		panic(err)
	}
	fmt.Fprint(os.Stdout, response.Stdout)
	fmt.Fprint(os.Stderr, response.Stderr)
	os.Exit(response.ExitCode)
}
