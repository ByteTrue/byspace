package main

import (
	"os"

	"github.com/ByteTrue/byspace/internal/cli"
	"github.com/ByteTrue/byspace/internal/terminal"
)

// version is set via -ldflags "-X main.version=..." at release build time.
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == terminal.WorkerRole {
		if len(os.Args) != 2 {
			os.Exit(1)
		}
		os.Exit(terminal.WorkerMain(version))
	}
	os.Exit(cli.Main(version, os.Args[1:], os.Stdout, os.Stderr))
}
