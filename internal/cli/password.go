package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/term"

	"github.com/ByteTrue/byspace/internal/daemon"
)

func setPassword(ctx context.Context, o options) (result, error) {
	action := "password_removed"
	hash := ""
	if !o.remove {
		action = "password_set"
		var input []byte
		if o.stdin {
			scanner := bufio.NewScanner(io.LimitReader(os.Stdin, 75))
			if !scanner.Scan() {
				return nil, errors.New("PASSWORD_REQUIRED: missing password")
			}
			input = scanner.Bytes()
		} else {
			fd := int(os.Stdin.Fd())
			if !term.IsTerminal(fd) {
				return nil, errors.New("PASSWORD_TTY_REQUIRED: use a terminal or --stdin")
			}
			fmt.Fprint(os.Stderr, "New host password: ")
			var err error
			input, err = term.ReadPassword(fd)
			if err != nil {
				return nil, err
			}
			fmt.Fprint(os.Stderr, "\nConfirm password: ")
			confirm, err := term.ReadPassword(fd)
			fmt.Fprintln(os.Stderr)
			if err != nil {
				return nil, err
			}
			if !bytes.Equal(input, confirm) {
				return nil, errors.New("PASSWORD_MISMATCH: passwords differ")
			}
		}
		if len(input) < 1 || len(input) > 72 {
			return nil, errors.New("INVALID_PASSWORD: expected 1 to 72 UTF-8 bytes")
		}
		b, err := bcrypt.GenerateFromPassword(input, 12)
		if err != nil {
			return nil, err
		}
		hash = string(b)
	}
	data, err := daemon.Access(ctx, o.home, daemon.AccessRequest{Type: "local.password", LocalHash: hash})
	if err != nil {
		return nil, err
	}
	return result{"action": action, "appliedLive": data["offline"] == false, "passwordConfigured": hash != "", "configPath": filepath.Join(o.home, "config.json"), "disconnectedSessionCount": data["disconnectedSessionCount"]}, nil
}
