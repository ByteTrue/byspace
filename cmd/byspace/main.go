package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/ByteTrue/byspace/internal/cli"
)

var runDesktop func(context.Context, []string) error

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	var err error
	if runDesktop != nil && (len(os.Args) == 1 || os.Args[1] == "desktop") {
		err = runDesktop(ctx, os.Args[min(2, len(os.Args)):])
	} else {
		err = cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	}
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
