// Test forge CLI for the checkout publication fixtures.
package main

import (
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/ByteTrue/byspace/internal/proc"
)

func main() {
	args := os.Args[1:]
	if len(args) < 2 {
		os.Exit(1)
	}
	switch strings.Join(args[:2], " ") {
	case "auth status":
		return
	case "repo set-default":
		if len(args) == 3 && args[2] == "--view" {
			fmt.Println(os.Getenv("BYSPACE_TEST_FORGE_DEFAULT"))
			return
		}
	case "pr list":
		fmt.Println("[]")
		return
	case "api graphql":
		fmt.Println(`{"data":{"repository":{"pullRequests":{"nodes":[]}}}}`)
		return
	case "pr create":
		if err := os.WriteFile(os.Getenv("BYSPACE_TEST_FORGE_CALLS"), []byte(strings.Join(args, "\n")), 0600); err != nil {
			panic(err)
		}
		fmt.Println("https://github.com/byspace-test/fixture/pull/42")
		return
	}
	if args[0] == "api" {
		for _, arg := range args[1:] {
			const prefix = "repos/byspace-test/fixture/git/ref/heads/"
			suffix, ok := strings.CutPrefix(arg, prefix)
			if !ok {
				continue
			}
			head, err := url.PathUnescape(suffix)
			if err != nil {
				panic(err)
			}
			remote := git("remote", "get-url", "--push", "origin")
			fmt.Println(git("--git-dir", remote, "rev-parse", "refs/heads/"+head))
			return
		}
	}
	os.Exit(1)
}

func git(args ...string) string {
	output, err := proc.Command("git", args...).Output()
	if err != nil {
		panic(err)
	}
	return strings.TrimSpace(string(output))
}
