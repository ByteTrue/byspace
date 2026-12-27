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
		Args           string
		Prefix         bool
		Stdout, Stderr string
		Exit           int
	}
	if err := json.Unmarshal(data, &rules); err != nil {
		panic(err)
	}
	args := strings.Join(os.Args[1:], " ")
	for _, rule := range rules {
		if args == rule.Args || (rule.Prefix && strings.HasPrefix(args, rule.Args)) {
			fmt.Print(rule.Stdout)
			fmt.Fprint(os.Stderr, rule.Stderr)
			os.Exit(rule.Exit)
		}
	}
	fmt.Fprintln(os.Stderr, "unexpected arguments:", args)
	os.Exit(1)
}
