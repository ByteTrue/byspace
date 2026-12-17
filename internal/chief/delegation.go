package chief

import (
	"crypto/sha256"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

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
	switch fmt.Sprintf("%x", sha256.Sum256([]byte(body))) {
	case "01568ce0fadde41e5f84ff25322c9ec4210eece04148ffcbc0f6bd59082b3896", // 551c3124
		"6c9b65e5a4f6e7d3224da3d9cb9f974242814400e2f2b5d4c1c1ac9f912adfc6", // 6e06b769
		"68649da1e449f3224a6bfcfefc3bb4200e62d2d08a609168d655fd9c7dc862e6", // 2c08eb32
		"21070dad2e5852af81d538509479b53ace1d1302c3f99fbf8cff6acd9ce27550": // 32eae238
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
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := f.WriteString(skills.Delegation()); err != nil {
		f.Close()
		return err
	}
	return f.Close()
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
	return strings.ReplaceAll(string(data), "\r\n", "\n"), info.Mode().Perm()
}

// Recheck on every context sync, including after a user edits or removes a file.
func delegationRoute(ws string) string {
	legacy, _ := readDelegationFile(filepath.Join(ws, legacyDelegation))
	if strings.HasPrefix(legacy, "---\n") {
		_, legacy, _ = strings.Cut(legacy, "\n---\n")
	}
	if strings.TrimSpace(legacy) != "" && legacy != delegationRedirect {
		return legacyDelegation
	}
	ref, _ := readDelegationFile(filepath.Join(ws, delegationReference))
	if ref != "" && ref == strings.ReplaceAll(skills.Delegation(), "\r\n", "\n") {
		return delegationReference
	}
	return ""
}
