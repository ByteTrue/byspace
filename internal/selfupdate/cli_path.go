package selfupdate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func sameFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	return err == nil && os.SameFile(sa, sb)
}

const shimName = "byspace.cmd"

func shimText(exe string) string {
	name := filepath.Base(strings.ReplaceAll(exe, `\`, "/"))
	return "@echo off\r\nrem added by BySpace (Settings > Command line): runs " + name + " in this folder\r\n\"%~dp0" + name + "\" %*\r\n"
}

func needsShim(exe string) bool {
	return !strings.EqualFold(filepath.Base(strings.ReplaceAll(exe, `\`, "/")), "byspace.exe")
}

func writeShim(exe string) (string, error) {
	if !needsShim(exe) {
		return "", nil
	}
	p := filepath.Join(filepath.Dir(exe), shimName)
	want := shimText(exe)
	if b, err := os.ReadFile(p); err == nil && string(b) == want {
		return p, nil
	}
	if err := os.WriteFile(p, []byte(want), 0o755); err != nil {
		return "", fmt.Errorf("writing %s: %w", p, err)
	}
	return p, nil
}

func shimRuns(cmd, exe string) bool {
	if !strings.EqualFold(filepath.Base(cmd), shimName) || !strings.EqualFold(filepath.Dir(cmd), filepath.Dir(exe)) {
		return false
	}
	b, err := os.ReadFile(cmd)
	return err == nil && string(b) == shimText(exe)
}

func pathFirst(v, dir string) string {
	same := func(d string) bool {
		return strings.EqualFold(strings.TrimRight(strings.TrimSpace(d), `\`), strings.TrimRight(dir, `\`))
	}
	out := []string{dir}
	for _, d := range strings.Split(v, ";") {
		if strings.TrimSpace(d) != "" && !same(d) {
			out = append(out, d)
		}
	}
	return strings.Join(out, ";")
}
