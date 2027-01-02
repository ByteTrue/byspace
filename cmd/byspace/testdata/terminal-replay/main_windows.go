package main

import (
	"golang.org/x/sys/windows"
	"os"
)

func prepareConsole() {
	out := windows.Handle(os.Stdout.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(out, &mode); err != nil {
		panic(err)
	}
	if err := windows.SetConsoleMode(out, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err != nil {
		panic(err)
	}
}
