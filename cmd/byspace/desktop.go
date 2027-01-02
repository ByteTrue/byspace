//go:build (windows && !headless) || (desktop && cgo && ((linux && amd64) || (darwin && arm64)))

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"github.com/ByteTrue/byspace/internal/desktop"
)

func init() {
	runDesktop = func(ctx context.Context, args []string) error {
		if runtime.GOOS == "linux" && os.Getenv("WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS") != "" {
			return errors.New("BySpace requires the WebKitGTK process sandbox")
		}
		home := os.Getenv("BYSPACE_HOME")
		if len(args) == 3 && args[0] == "--after-update" && args[1] == "--home" {
			if err := desktop.AwaitUpdateExit(); err != nil {
				return err
			}
			args = args[1:]
		}
		var target map[string]any
		if len(args) > 0 {
			target = desktop.Navigation(args[len(args)-1])
			if target != nil {
				args = args[:len(args)-1]
			}
		}
		if len(args) == 2 && args[0] == "--home" {
			home = args[1]
		} else if len(args) != 0 {
			return errors.New("usage: byspace desktop [--home path]")
		}
		if home == "" {
			dir, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			home = filepath.Join(dir, ".byspace")
		}
		return desktop.Run(ctx, home, target)
	}
}
