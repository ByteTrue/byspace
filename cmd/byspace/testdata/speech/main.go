// Offline boundary fixture, never loads a model or opens an audio device.
package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
)

func main() {
	if os.Getenv("PATH") != "" || os.Getenv("CODEX_HOME") != "" {
		os.Exit(1)
	}
	args := os.Args[1:]
	last := args[len(args)-1]
	if last == "Synthetic reply" {
		for _, arg := range args {
			if path, ok := strings.CutPrefix(arg, "--output-filename="); ok {
				data := []byte("RIFF....WAVEfmt ....................data........")
				binary.LittleEndian.PutUint32(data[4:], 40)
				binary.LittleEndian.PutUint32(data[16:], 16)
				binary.LittleEndian.PutUint32(data[20:], 65537)
				binary.LittleEndian.PutUint32(data[24:], 24000)
				binary.LittleEndian.PutUint32(data[28:], 48000)
				binary.LittleEndian.PutUint32(data[32:], 1048578)
				binary.LittleEndian.PutUint32(data[40:], 4)
				if os.WriteFile(path, data, 0600) != nil {
					os.Exit(1)
				}
				return
			}
		}
		os.Exit(1)
	}
	b, e := os.ReadFile(last)
	if e != nil || len(b) < 44 || string(b[:4]) != "RIFF" || !strings.Contains(strings.Join(args, " "), "--encoder=") {
		os.Exit(1)
	}
	fmt.Println(`{"text":"synthetic spoken input"}`)
}
