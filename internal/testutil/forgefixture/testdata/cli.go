package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "rules.json"))
	if err != nil {
		panic(err)
	}
	var rules []struct {
		Args                    string
		Prefix                  bool
		Stdout, Stderr          string
		NextStdout, ThirdStdout string
		Exit                    int
	}
	if err := json.Unmarshal(data, &rules); err != nil {
		panic(err)
	}
	args := strings.Join(os.Args[1:], " ")
	previousCalls := 0
	// Optional recording for sequential read/recheck/write tests.
	if os.Getenv("BYSPACE_FIXTURE_CALL_LOG") == "1" {
		path := filepath.Join(filepath.Dir(exe), "calls.jsonl")
		previous, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			panic(err)
		}
		line, err := json.Marshal(args)
		if err != nil {
			panic(err)
		}
		// A concurrent status poll can have a stale snapshot. Append its whole
		// record in one write so it can't erase a lookup before the recheck.
		log, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			panic(err)
		}
		record := append(line, '\n')
		_, err = log.Write(record)
		closeErr := log.Close()
		if err != nil {
			panic(err)
		}
		if closeErr != nil {
			panic(closeErr)
		}
		previousCalls = strings.Count(string(previous), string(line))
	}
	for _, rule := range rules {
		if args == rule.Args || (rule.Prefix && strings.HasPrefix(args, rule.Args)) {
			if previousCalls >= 2 && rule.ThirdStdout != "" {
				fmt.Print(rule.ThirdStdout)
				return
			}
			if previousCalls > 0 && rule.NextStdout != "" {
				fmt.Print(rule.NextStdout)
				return
			}
			fmt.Print(rule.Stdout)
			fmt.Fprint(os.Stderr, rule.Stderr)
			os.Exit(rule.Exit)
		}
	}
	fmt.Fprintln(os.Stderr, "unexpected arguments:", args)
	os.Exit(1)
}
