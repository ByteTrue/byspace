//go:build desktop && cgo && ((linux && amd64) || (darwin && arm64))

package main

import (
	"runtime"
	"testing"
)

func TestDesktopEntryPoint(t *testing.T) {
	if runDesktop == nil {
		t.Fatal("desktop build has no Wails entry")
	}
	if err := runDesktop(t.Context(), []string{"--invalid"}); err == nil || err.Error() != "usage: byspace desktop [--home path]" {
		t.Fatal(err)
	}
}

func TestDesktopRejectsDisabledWebKitSandbox(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("WebKitGTK only")
	}
	t.Setenv("WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS", "1")
	if err := runDesktop(t.Context(), []string{"--home", t.TempDir(), "--invalid"}); err == nil || err.Error() != "BySpace requires the WebKitGTK process sandbox" {
		t.Fatal(err)
	}
}
