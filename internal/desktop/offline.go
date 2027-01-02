package desktop

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/mod/semver"
)

// OfflineUpdate is supplied by the native launcher, never by renderer input.
// A development build has neither a publisher key nor an install target.
type OfflineUpdate struct {
	PublicKey  string
	Executable string
	Restart    func() error
}

var errVersionInstalled = errors.New("BySpace version already installed")

func (o OfflineUpdate) verify(dir, channel string, dst io.Writer) (release, error) {
	var r release
	key, err := base64.StdEncoding.DecodeString(o.PublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return r, errors.New("No BySpace publisher key configured")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return r, err
	}
	defer root.Close()
	read := func(name string, limit int64) ([]byte, error) {
		f, err := root.Open(name)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
			return nil, errors.New("Invalid offline manifest")
		}
		return io.ReadAll(io.LimitReader(f, limit+1))
	}
	manifest, err := read("manifest.json", 128<<10)
	if err != nil {
		return r, err
	}
	sig, err := read("manifest.sig", ed25519.SignatureSize)
	if err != nil || !ed25519.Verify(key, manifest, sig) {
		return r, errors.New("Invalid BySpace publisher signature")
	}
	if json.Unmarshal(manifest, &r) != nil || r.Product != "BySpace" || r.Platform != runtime.GOOS || r.Arch != runtime.GOARCH || r.Channel != channel || !semver.IsValid("v"+Version) || semver.Compare("v"+r.Version, "v"+Version) < 0 {
		return r, errors.New("Wrong product, platform, channel or update version")
	}
	if semver.Compare("v"+r.Version, "v"+Version) == 0 {
		return r, errVersionInstalled
	}
	f, err := root.Open(updateBinary())
	if err != nil {
		return r, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 512<<20 {
		return r, errors.New("Invalid update package size")
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(f, info.Size()+1))
	if err != nil || n != info.Size() || fmt.Sprintf("%x", hash.Sum(nil)) != r.SHA256 {
		return r, errors.New("BySpace package digest mismatch")
	}
	return r, nil
}

func (o OfflineUpdate) install(dir, channel string, confirm func(string) bool) (string, error) {
	if o.Executable == "" || o.Restart == nil || confirm == nil {
		return "", errors.New("No approved BySpace installer")
	}
	current, err := os.Lstat(o.Executable)
	name := filepath.Base(o.Executable)
	if err != nil || !current.Mode().IsRegular() || name != updateBinary() && !(runtime.GOOS == "windows" && strings.EqualFold(name, updateBinary())) {
		return "", errors.New("Invalid BySpace install target")
	}
	f, err := os.CreateTemp(filepath.Dir(o.Executable), ".byspace-candidate-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	r, err := o.verify(dir, channel, f)
	if err == nil && runtime.GOOS != "windows" {
		err = f.Chmod(0700)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil {
		return "", err
	} else if closeErr != nil {
		return "", closeErr
	}
	if !confirm(r.Version) {
		return "", errors.New("Update cancelled")
	}
	// Keep a link to the previous file until the new launch succeeds.
	// Link fails closed when a previous recovery is still pending.
	backup := o.Executable + ".previous"
	if err = os.Link(o.Executable, backup); err != nil {
		return "", err
	}
	if err = os.Rename(f.Name(), o.Executable); err != nil {
		os.Remove(backup)
		return "", err
	}
	if err = o.Restart(); err != nil {
		if restore := os.Rename(backup, o.Executable); restore != nil {
			return "", fmt.Errorf("Update failed, previous program retained at %s: %w", backup, restore)
		}
		return "", err
	}
	// The old image can remain mapped until this desktop and its managed
	// daemon exit. A cleanup failure cannot undo a successful restart.
	_ = os.Remove(backup)
	return r.Version, nil
}

func updateBinary() string {
	if runtime.GOOS == "windows" {
		return "BySpace.exe"
	}
	return "byspace"
}
