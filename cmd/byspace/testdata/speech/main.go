// Offline boundary fixture, never loads a model or opens an audio device.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	if os.Getenv("PATH") != "" || os.Getenv("CODEX_HOME") != "" {
		os.Exit(1)
	}
	args := os.Args[1:]
	last := args[len(args)-1]
	// Report only the presence of the known synthetic marker, never argv.
	if strings.Contains(strings.Join(args, " "), "Synthetic reply") {
		exe, _ := os.Executable()
		_ = os.WriteFile(filepath.Join(filepath.Dir(exe), "argv-leak"), []byte("marker"), 0600)
		os.Exit(1)
	}
	b, e := os.ReadFile(last)
	if e != nil || len(b) < 44 || string(b[:4]) != "RIFF" || !strings.Contains(strings.Join(args, " "), "--encoder=") {
		os.Exit(1)
	}
	if len(b) == 44+480000 && b[44] == 'x' {
		fmt.Printf(`{"text":"%s"}`, strings.Repeat("x", 1<<19))
		return
	}
	if len(b) == 44+480000 && b[44] == 'a' {
		fmt.Println(`{"text":"first segment"}`)
		return
	}
	fmt.Println(`{"text":"synthetic spoken input"}`)
}
