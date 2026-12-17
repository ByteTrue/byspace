package chief

import (
	"cmp"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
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
		return
	}
	path := filepath.Join(ws, legacyDelegation)
	body, mode := readDelegationFile(path)
	// A successful install can also mean a competing file already existed.
	// Only retire a shipped skill after verifying the actual replacement.
	if wasBundled(legacyDelegation, body) && delegationRoute(ws) == delegationReference {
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
	return string(data), info.Mode().Perm()
}

// Recheck on every context sync, including after a user edits or removes a file.
func delegationRoute(ws string) string {
	legacy, _ := readDelegationFile(filepath.Join(ws, legacyDelegation))
	stock := wasBundled(legacyDelegation, legacy)
	if !stock && hasDelegationInstructions(ws, normalizeLF(legacy)) {
		return legacyDelegation
	}
	ref, _ := readDelegationFile(filepath.Join(ws, delegationReference))
	ref = normalizeLF(ref)
	shared := normalizeLF(skills.Delegation())
	if ref != "" && ref == shared {
		return delegationReference
	}
	// Missing or truncated installs can fall back to stock. Unrelated text
	// is an ownership conflict: keep both files but advertise neither.
	if stock && strings.HasPrefix(shared, ref) {
		return legacyDelegation
	}
	return ""
}

var (
	delegationProjectScope  = regexp.MustCompile(`(?i)^\s+(?:in|from|at)\s+(?:(?:the|this|that|your)\s+)?(?:project|repo|repository|checkout|worktree)\b`)
	delegationFileDirective = regexp.MustCompile(`(?i)(?:\b(?:read|follow|see|consult|open|use|check)|阅读|参阅|参考|查看|检查|打开|遵循)\s*$`)
	delegationListJoin      = regexp.MustCompile(`(?i)^\s*(?:[,，、]\s*(?:and|or)?|and|or|和|或)\s*$`)
	delegationComment       = regexp.MustCompile(`(?s)<!--.*?(?:-->|$)`)
	// Match a whole inline link so a backticked label isn't a second file pointer.
	delegationPointer = regexp.MustCompile("(?i)\\[[^]]*\\]\\(([^)]*)(?:\\)|$)|`([^`]+\\.md)`")
)

func hasDelegationInstructions(ws, body string) bool {
	body = strings.TrimSpace(strings.TrimPrefix(body, "\ufeff"))
	if strings.HasPrefix(body, "---\n") {
		_, body, _ = strings.Cut(body, "\n---\n")
		body = strings.TrimSpace(body)
	}
	if !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
		return false
	}
	body = delegationComment.ReplaceAllString(body, "")
	hasInstructions := false
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "---" || strings.HasPrefix(line, "#") || line == strings.TrimSpace(delegationRedirect) {
			continue
		}
		if !delegationPointersAvailable(ws, body, line) {
			return false
		}
		hasInstructions = true
	}
	return hasInstructions
}

// Treat explicit relative paths and links as skill dependencies. A bare
// filename in prose may belong to the project; require a file directive.
func delegationPointersAvailable(ws, body, line string) bool {
	inList := false
	for _, match := range delegationPointer.FindAllStringSubmatch(line, -1) {
		prefix, rest, _ := strings.Cut(line, match[0])
		line = rest
		name := match[2]
		inList = name == "" || localDelegationFile(name, prefix, rest, inList)
		if inList && !delegationLinkExists(ws, body, cmp.Or(match[1], name)) {
			return false
		}
	}
	return true
}

func localDelegationFile(name, prefix, rest string, inList bool) bool {
	if strings.EqualFold(name, "AGENTS.md") || delegationProjectScope.MatchString(rest) {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return true
	}
	return prefix == "" || delegationFileDirective.MatchString(prefix) || (inList && delegationListJoin.MatchString(prefix))
}

// Match simple Markdown headings in the same skill, including non-Latin titles.
func delegationHeading(body, fragment string) bool {
	for line := range strings.SplitSeq(body, "\n") {
		title, ok := strings.CutPrefix(strings.TrimSpace(line), "#")
		if !ok {
			continue
		}
		slug := strings.Join(strings.Fields(strings.Trim(title, "# \t")), "-")
		if slug != "" && strings.EqualFold(slug, fragment) {
			return true
		}
	}
	return false
}

// Resolve local Markdown links from SKILL.md without probing outside the workspace.
func delegationLinkExists(ws, body, target string) bool {
	// A quoted link title is not part of the local filename.
	target, _, _ = strings.Cut(strings.TrimSpace(target), ` "`)
	target = strings.Trim(target, "<>")
	if fragment, ok := strings.CutPrefix(target, "#"); ok {
		return delegationHeading(body, fragment)
	}
	if strings.Contains(target, "://") {
		return true
	}
	target, _, _ = strings.Cut(target, "#")
	target = strings.ReplaceAll(target, "\\", "/")
	if target == "" || strings.HasPrefix(target, "/") || filepath.VolumeName(target) != "" {
		return false
	}
	root, err := os.OpenRoot(ws)
	if err != nil {
		return false
	}
	defer root.Close()
	path := filepath.Join(filepath.Dir(legacyDelegation), target)
	info, err := root.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return false
	}
	data, err := root.ReadFile(path)
	return err == nil && strings.TrimSpace(string(data)) != ""
}
