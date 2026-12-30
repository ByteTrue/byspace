package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/ByteTrue/byspace/internal/desktop"
)

func init() {
	runDesktop = func(ctx context.Context, args []string) error {
		home := os.Getenv("BYSPACE_HOME")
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
