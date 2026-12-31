//go:build desktop && production && !headless

package main

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/desktop"
	"github.com/ByteTrue/byspace/internal/web"
)

func TestWindowsDesktopExports(t *testing.T) {
	if runDesktop == nil {
		t.Fatal("production desktop build has no Wails entry")
	}
	if _, err := web.Handler(); err != nil {
		t.Fatal(err)
	}
	if _, err := desktop.Assets(); err != nil {
		t.Fatal(err)
	}
}
