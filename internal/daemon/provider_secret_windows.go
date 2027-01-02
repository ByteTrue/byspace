package daemon

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

func protectProviderValue(value []byte) ([]byte, error) { return transformProviderValue(value, true) }
func unprotectProviderValue(value []byte) ([]byte, error) {
	return transformProviderValue(value, false)
}

// DPAPI scopes stored credentials to the Windows account running the daemon.
func transformProviderValue(value []byte, protect bool) ([]byte, error) {
	if len(value) == 0 || len(value) > 1<<20 {
		return nil, errors.New("invalid profile credential size")
	}
	in := windows.DataBlob{Size: uint32(len(value)), Data: &value[0]}
	var out windows.DataBlob
	var err error
	if protect {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	data := unsafe.Slice(out.Data, out.Size)
	defer clear(data)
	return append([]byte(nil), data...), nil
}
