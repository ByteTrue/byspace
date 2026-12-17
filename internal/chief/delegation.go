package chief

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/ByteTrue/byspace/internal/server/skills"
)

const (
	delegationReference = "references/delegation.md"
	legacyDelegation    = ".agents/skills/delegate-development/SKILL.md"
	// Keep old links working without pointing them at a potentially conflicting file.
	delegationRedirect = "Follow Project development in the Chief workspace AGENTS.md.\n"
)

func ensureDelegationReference(ws string) {
	if err := installDelegationReference(ws); err != nil {
		slog.Warn("chief: could not install delegation reference", "error", err)
	}
	path := filepath.Join(ws, legacyDelegation)
	body, mode := readDelegationFile(path)
	// Only retire exact shipped versions. A local edit is the user's preferred route.
	if wasBundled(legacyDelegation, body) {
		if err := AtomicWriteFile(path, []byte(delegationRedirect), mode); err != nil {
			slog.Warn("chief: could not upgrade delegation skill", "error", err)
		}
	}
}

func installDelegationReference(ws string) error {
	path := filepath.Join(ws, delegationReference)
	dir := filepath.Dir(path)
	if err := os.Mkdir(dir, 0o755); err != nil && !os.IsExist(err) {
		return err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return fmt.Errorf("expected a directory at %s", dir)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return err
	}
	// Link only a completed file. Unlike Rename, Link leaves a competing
	// install or a user's file created during the write untouched.
	f, err := os.CreateTemp(dir, ".delegation-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(skills.Delegation()); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Link(f.Name(), path); err != nil && !os.IsExist(err) {
		return err
	}
	return nil
}

func readDelegationFile(path string) (string, os.FileMode) {
	if dir, err := os.Lstat(filepath.Dir(path)); err != nil || !dir.IsDir() {
		return "", 0
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", 0
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", 0
	}
	return normalizeLF(string(data)), info.Mode().Perm()
}

// Recheck on every context sync, including after a user edits or removes a file.
func delegationRoute(ws string) string {
	legacy, _ := readDelegationFile(filepath.Join(ws, legacyDelegation))
	if hasDelegationInstructions(legacy) {
		return legacyDelegation
	}
	ref, _ := readDelegationFile(filepath.Join(ws, delegationReference))
	if ref != "" && ref == normalizeLF(skills.Delegation()) {
		return delegationReference
	}
	return ""
}

func hasDelegationInstructions(body string) bool {
	body = strings.TrimSpace(strings.TrimPrefix(body, "\ufeff"))
	if strings.HasPrefix(body, "---\n") {
		_, body, _ = strings.Cut(body, "\n---\n")
		body = strings.TrimSpace(body)
	}
	return body != "" && body != "---" && body != strings.TrimSpace(delegationRedirect) &&
		utf8.ValidString(body) && !strings.ContainsRune(body, 0)
}
