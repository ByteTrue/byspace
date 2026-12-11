package daemon

import (
	"errors"
	"os"
	"strings"

	"github.com/ByteTrue/byspace/internal/selfupdate"
)

// registrationExecutable is the program a registration starts: the executable this process is
// running from.
func registrationExecutable() (string, error) {
	// An AppImage runs from a mount that exists only while it runs; the file the user launched is
	// what has to come back at login.
	if p := strings.TrimSpace(os.Getenv("APPIMAGE")); p != "" {
		return p, nil
	}
	exe, err := selfupdate.Executable()
	if err != nil {
		return "", err
	}
	if strings.Contains(exe, "/AppTranslocation/") {
		return "", errors.New("move BySpace.app to /Applications first, then enable Open at login")
	}
	return exe, nil
}

func userHomeDir() (string, error) { return os.UserHomeDir() }
