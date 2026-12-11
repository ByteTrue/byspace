//go:build windows

package daemon

import (
	"errors"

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
