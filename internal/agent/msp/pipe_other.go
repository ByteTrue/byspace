//go:build !windows

package msp

import "os"

func inputPipe() (*os.File, *os.File, error) { return os.Pipe() }
