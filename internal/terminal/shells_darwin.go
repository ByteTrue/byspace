//go:build darwin

package terminal

import (
	"os"
	"os/exec"
	"strings"
)

// readMacLoginShell asks dscl for the user's configured login shell.
func readMacLoginShell() string {
	user := strings.TrimSpace(os.Getenv("USER"))
	if user == "" {
		return ""
	}
	out, err := exec.Command("dscl", ".", "-read", "/Users/"+user, "UserShell").Output()
	if err != nil {
		return ""
	}
	// `UserShell: /bin/zsh`
	if _, value, ok := strings.Cut(string(out), ":"); ok {
		return strings.TrimSpace(value)
	}
	return ""
}
