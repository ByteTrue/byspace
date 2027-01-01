// Emit a full-screen application through the Windows console, including a redraw.
package main

import (
	"bufio"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

func main() {
	out := windows.Handle(os.Stdout.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(out, &mode); err != nil {
		panic(err)
	}
	if err := windows.SetConsoleMode(out, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err != nil {
		panic(err)
	}
	if len(os.Args) > 1 && os.Args[1] == "attention" {
		fmt.Print("\x1b]7501;state=blocked:kind=permission\x07")
		bufio.NewScanner(os.Stdin).Scan()
		return
	}
	fmt.Print("\x1b[2J\x1b[HPRIMARY界")
	time.Sleep(100 * time.Millisecond)
	fmt.Print("\x1b[?1049h\x1b[2J\x1b[HOUTDATED\r\x1b[2K")
	os.Stdout.Write(make([]byte, 2400000))
	fmt.Print("\x1b[2;3H\x1b[31mALT界\x1b[0m\x1b[?2004h\x1b[5 q\x1b]4;1;rgb:aa/bb/cc\x07")
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		fmt.Print("\x1b[4;1HREADY")
	}
}
