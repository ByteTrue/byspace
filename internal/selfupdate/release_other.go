//go:build !darwin

package selfupdate

import (
	"context"
	"fmt"
)

func unpackAppArchive(context.Context, string, string) ([]byte, error) {
	return nil, fmt.Errorf("extracting the macOS app bundle is only supported on darwin")
}
