package store

import (
	"errors"
	"os"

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
		list = []T{}
	}
	return list, nil
}

func writeJSONArray[T any](filePath string, records []T) error {
	if records == nil {
		records = []T{}
	}
	return home.WriteJSONFile(filePath, records, 0o600)
}
