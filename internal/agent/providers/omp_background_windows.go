//go:build windows

package providers

import (
	"errors"

	"golang.org/x/sys/windows"
)

func ompTransientResponseReadError(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
