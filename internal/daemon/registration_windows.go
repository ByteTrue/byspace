//go:build windows

package daemon

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"unicode/utf16"

	"golang.org/x/sys/windows/registry"
)

const (
	runKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	approvedKey = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
)

// loginEntryBase is the name of the default home's login entry, and what separates another home's
// key from it. On Windows the entry is a value under the current user's Run key.
func loginEntryBase() (base, separator string) { return "BySpace", "-" }

// runKeyStore is Windows's login entries: one value per entry under the current user's Run key.
// Writing or deleting a value there says nothing to a process that is already running.
type runKeyStore struct{}

// platformLoginStore is the current user's Run key.
func platformLoginStore() (LoginStore, error) { return runKeyStore{}, nil }

// platformLegacyServices is empty: older builds installed no service on Windows.
func platformLegacyServices() []LegacyService { return nil }

func (runKeyStore) Exists(label string) (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer k.Close()
	if _, _, err := k.GetStringValue(label); err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (runKeyStore) Put(label string, args []string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.SetStringValue(label, renderRunCommand(args)); err != nil {
		return err
	}
	// The daemon's preference is what the machine follows: an entry the user switched off in the
	// system's startup settings is switched on again.
	return clearSwitchedOff(label)
}

func (runKeyStore) Drop(label string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(label); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// SwitchedOff reports whether the Task Manager startup list disabled the entry.
func (runKeyStore) SwitchedOff(label string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, approvedKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	b, _, err := k.GetBinaryValue(label)
	return err == nil && len(b) > 0 && b[0]&1 == 1
}

func (runKeyStore) Location(label string) string {
	return `HKCU\` + runKey + `\` + label
}

func clearSwitchedOff(label string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, approvedKey, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	defer k.Close()
	if err := k.DeleteValue(label); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// Snapshot includes StartupApproved because Put clears a user's disabled
// override after updating Run. Restore both even if one write is denied.
func (runKeyStore) Snapshot(label string) (func() error, error) {
	run, err := readLoginValue(runKey, label)
	if err != nil {
		return nil, err
	}
	approved, err := readLoginValue(approvedKey, label)
	if err != nil {
		return nil, err
	}
	return func() error { return errors.Join(run.restore(runKey, label), approved.restore(approvedKey, label)) }, nil
}

type loginValue struct {
	kind uint32
	data string
}

func readLoginValue(path, label string) (loginValue, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return loginValue{}, nil
	}
	if err != nil {
		return loginValue{}, err
	}
	defer k.Close()
	n, kind, err := k.GetValue(label, nil)
	if errors.Is(err, registry.ErrNotExist) {
		return loginValue{}, nil
	}
	if err != nil {
		return loginValue{}, err
	}
	buf := make([]byte, n)
	size, typ, err := k.GetValue(label, buf)
	if err != nil {
		return loginValue{}, err
	}
	if size != n || typ != kind {
		return loginValue{}, errors.New("login entry changed during read")
	}
	switch kind {
	case registry.BINARY:
		return loginValue{kind, string(buf)}, nil
	case registry.SZ, registry.EXPAND_SZ:
		// Reject malformed strings rather than losing trailing or invalid data.
		s, _, err := k.GetStringValue(label)
		if err != nil {
			return loginValue{}, err
		}
		raw, err := binary.Append(nil, binary.LittleEndian, utf16.Encode([]rune(s+"\x00")))
		if err == nil && bytes.Equal(raw, buf) {
			return loginValue{kind, s}, nil
		}
	}
	return loginValue{}, fmt.Errorf("cannot safely restore registry value %s\\%s", path, label)
}

func (v loginValue) restore(path, label string) error {
	if current, err := readLoginValue(path, label); err == nil && current == v {
		return nil
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	switch v.kind {
	case registry.SZ:
		return k.SetStringValue(label, v.data)
	case registry.EXPAND_SZ:
		return k.SetExpandStringValue(label, v.data)
	case registry.BINARY:
		return k.SetBinaryValue(label, []byte(v.data))
	default:
		err = k.DeleteValue(label)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
}
