package desktop

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// WKWebsiteDataStore takes an identifier, not a path. A random seed per
// workspace survives restarts but is discarded on clear. Bind the identifier
// to its directory so a copied marker cannot select a different partition.
func webKitStoreID(dir string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	const marker = ".byspace-webkit"
	var seed [32]byte
	f, err := root.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		rand.Read(seed[:])
		_, err = f.Write(seed[:])
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return "", err
		}
	} else if os.IsExist(err) {
		info, err := root.Lstat(marker)
		if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(seed)) {
			return "", errors.New("invalid WebKit partition marker")
		}
		f, err := root.Open(marker)
		if err != nil {
			return "", err
		}
		defer f.Close()
		if _, err := io.ReadFull(f, seed[:]); err != nil {
			return "", err
		}
	} else {
		return "", err
	}
	hash := sha256.Sum256(append(seed[:], dir...))
	hash[6] = hash[6]&0x0f | 0x40
	hash[8] = hash[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", hash[:4], hash[4:6], hash[6:8], hash[8:10], hash[10:16]), nil
}

func (h *Host) clearStores(profile string) error {
	if h.clearNativeStore == nil {
		return nil
	}
	entries, err := os.ReadDir(profile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		key, err := hex.DecodeString(entry.Name())
		if !entry.IsDir() || err != nil || len(key) != 32 {
			continue
		}
		id, err := webKitStoreID(filepath.Join(profile, entry.Name()))
		if err != nil {
			return err
		}
		if err := h.clearNativeStore(id); err != nil {
			return err
		}
	}
	return nil
}
