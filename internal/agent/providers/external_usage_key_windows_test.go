//go:build windows

package providers_test

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"golang.org/x/sys/windows"
)

// A junction is an owned fixture and needs no symlink privilege or OS setting change.
func usageKeyJunction(t *testing.T, target string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "junction")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(ptr, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	substitute := utf16.Encode([]rune(`\??\` + target))
	printName := utf16.Encode([]rune(target))
	data := make([]byte, 16+2*(len(substitute)+1+len(printName)+1))
	binary.LittleEndian.PutUint32(data[0:], windows.IO_REPARSE_TAG_MOUNT_POINT)
	binary.LittleEndian.PutUint16(data[4:], uint16(len(data)-8))
	binary.LittleEndian.PutUint16(data[10:], uint16(len(substitute)*2))
	binary.LittleEndian.PutUint16(data[12:], uint16((len(substitute)+1)*2))
	binary.LittleEndian.PutUint16(data[14:], uint16(len(printName)*2))
	for i, char := range substitute {
		binary.LittleEndian.PutUint16(data[16+2*i:], char)
	}
	for i, char := range printName {
		binary.LittleEndian.PutUint16(data[16+2*(len(substitute)+1+i):], char)
	}
	var returned uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &returned, nil); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExternalUsageRejectsWindowsReparseKeyPath(t *testing.T) {
	c := usageIntegration(t)
	target := filepath.Dir(c.CredentialFile)
	junction := usageKeyJunction(t, target)
	c.CredentialFile = filepath.Join(junction, filepath.Base(c.CredentialFile))
	// Never point this fixture at a remote target: rejecting this owned local
	// junction proves the path walker cannot follow any reparse point.
	transport := &usageTransport{t: t, status: 200, endpoint: "https://openrouter.ai/api/v1/key", body: `{"data":{"usage_daily":0,"usage_weekly":0,"usage_monthly":0}}`}
	_, err := providers.NewExternalUsageReader(transport).Read(t.Context(), c)
	if err == nil || transport.calls != 0 {
		t.Fatal("reparse path reached key data or transport")
	}
}
