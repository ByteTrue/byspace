package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ByteTrue/byspace/internal/home"
)

func readJSONArray[T any](filePath string) ([]T, error) {
	var list []T
	if err := home.ReadJSONFile(filePath, &list); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []T{}, nil
		}
		return nil, err
	}
	if list == nil {
		return nil, fmt.Errorf("parse %s: expected a JSON array", filepath.Base(filePath))
	}
	return list, nil
}

func writeJSONArray[T any](filePath string, records []T) error {
	if records == nil {
		records = []T{}
	}
	return home.WriteJSONFile(filePath, records, 0o600)
}
