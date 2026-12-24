package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ByteTrue/byspace/internal/server/skills"
)

// Ported from packages/server/src/server/orchestration-skills/internal/operations.ts
// (getSkillsStatus / applySkills) and sync.ts. The shapes matter: the app renders the three
// states and the per-op target list, so a fabricated "up-to-date" makes the UI lie about
// drifted or missing skill copies.

// SkillTargetIDs are the agent homes BySpace can write, in a stable order.
var SkillTargetIDs = []string{"agents", "claude"}

// skillFiles maps a skill-relative file path to its SHA-256.
type skillFiles map[string]string

// skillOp is a single add/update/delete convergence step for one skill.
type skillOp struct {
	Kind    string   `json:"kind"`
	Name    string   `json:"name"`
	Targets []string `json:"targets"`
}

// skillsStatus mirrors SkillsStatus in node.
type skillsStatus struct {
	State     string              `json:"state"`
	Ops       []skillOp           `json:"ops"`
	Available []string            `json:"available"`
	Installed []string            `json:"installed"`
	Targets   map[string][]string `json:"targets"`
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// listBundledSkills returns the skill directories shipped with the repo, sorted.
func listBundledSkills(sourceDir string) []string {
	entries, err := os.ReadDir(sourceDir)
	if err != nil {
		return []string{}
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Slice(out, func(i, j int) bool { return compareStrings(out[i], out[j]) < 0 })
	return out
}

// skillHome is one writable agent home.
type skillHome struct {
	ID  string
	Dir string
}

func skillHomes(userHome string) []skillHome {
	return []skillHome{
		{ID: "agents", Dir: filepath.Join(userHome, ".agents", "skills")},
		{ID: "claude", Dir: filepath.Join(userHome, ".claude", "skills")},
	}
}

// hashSkills fingerprints every file of the named skills inside dir.
func hashSkills(dir string, names []string) map[string]skillFiles {
	out := make(map[string]skillFiles, len(names))
	for _, name := range names {
		skillDir := filepath.Join(dir, name)
		files := skillFiles{}
		var walk func(rel string)
		walk = func(rel string) {
			entries, err := os.ReadDir(filepath.Join(skillDir, rel))
			if err != nil {
				return
			}
			for _, e := range entries {
				childRel := filepath.Join(rel, e.Name())
				if e.IsDir() {
					walk(childRel)
					continue
				}
				f, openErr := os.Open(filepath.Join(skillDir, childRel))
				if openErr != nil {
					continue
				}
				h := sha256.New()
				_, _ = io.Copy(h, f)
				_ = f.Close()
				files[childRel] = hex.EncodeToString(h.Sum(nil))
			}
		}
		walk(".")
		if _, err := os.Stat(skillDir); err == nil {
			out[name] = files
		}
	}
	return out
}

func bundleFilesMatch(bundle, disk skillFiles) bool {
	for rel, sha := range bundle {
		if disk[rel] != sha {
			return false
		}
	}
	return true
}

// resolveDesiredSkills mirrors node: "all" follows the bundle as it grows, "custom" is explicit.
func resolveDesiredSkills(selection map[string]any, available []string) map[string]bool {
	desired := make(map[string]bool)
	mode, _ := selection["mode"].(string)
	if mode == "custom" {
		// Filtered against what the bundle actually ships. A name left over from an older
		// bundle (the skill was renamed or removed) would otherwise be "desired" with no source
		// to copy from, which fails the whole reconcile instead of dropping one entry — and the
		// user has no way to see or fix that selection.
		availableSet := make(map[string]bool, len(available))
		for _, name := range available {
			availableSet[name] = true
		}
		raw, _ := selection["skills"].([]any)
		for _, item := range raw {
			if name, ok := item.(string); ok && availableSet[name] {
				desired[name] = true
			}
		}
		return desired
	}
	for _, name := range available {
		desired[name] = true
	}
	return desired
}

// A different hash may represent a valid customization. Preview the same
// repair policy used by the installer without allowing any filesystem writes.
func skillNeedsRepair(sourceDir, targetDir, name string) bool {
	pending := errors.New("skill repair required")
	preview := func(string, []byte, []byte, os.FileMode) error { return pending }
	return repairBySpaceSkill(sourceDir, targetDir, name, preview, nil) != nil
}

// diffSkills is the port of diff(): per skill, work out which selected homes are missing it,
// which have different bytes, and which hold a copy the selection no longer wants.
func diffSkills(
	sourceDir string,
	bundle map[string]skillFiles,
	homes []skillHome,
	disks []map[string]skillFiles,
	names []string,
	desired map[string]bool,
	selected map[string]bool,
) []skillOp {
	ops := make([]skillOp, 0)
	for _, name := range names {
		var b skillFiles
		if desired[name] {
			b = bundle[name]
		}
		var missing, changed, unexpected []string
		for i, home := range homes {
			files, ok := disks[i][name]
			if b != nil && selected[home.ID] {
				if !ok {
					missing = append(missing, home.ID)
				} else if !bundleFilesMatch(b, files) && skillNeedsRepair(sourceDir, home.Dir, name) {
					changed = append(changed, home.ID)
				}
				continue
			}
			if ok {
				unexpected = append(unexpected, home.ID)
			}
		}
		switch {
		case b == nil:
			if len(unexpected) > 0 {
				ops = append(ops, skillOp{Kind: "delete", Name: name, Targets: unexpected})
			}
		default:
			if len(missing) > 0 || len(changed) > 0 {
				targets := append(append([]string{}, missing...), changed...)
				kind := "update"
				if len(changed) == 0 && len(missing) == len(targets) {
					kind = "add"
				}
				ops = append(ops, skillOp{Kind: kind, Name: name, Targets: targets})
			}
			if len(unexpected) > 0 {
				ops = append(ops, skillOp{Kind: "delete", Name: name, Targets: unexpected})
			}
		}
	}
	return ops
}

// getSkillsStatus is the port of node's getSkillsStatus: a real three-state answer with the
// convergence plan, not a hardcoded label.
func getSkillsStatus(sourceDir, userHome string, selection map[string]any, selectedTargets []string) skillsStatus {
	available := listBundledSkills(sourceDir)
	names := available
	homes := skillHomes(userHome)
	selected := make(map[string]bool, len(selectedTargets))
	if len(selectedTargets) == 0 {
		selectedTargets = SkillTargetIDs
	}
	for _, id := range selectedTargets {
		selected[id] = true
	}

	bundle := hashSkills(sourceDir, available)
	disks := make([]map[string]skillFiles, 0, len(homes))
	installed := make([]string, 0)
	for _, home := range homes {
		disk := hashSkills(home.Dir, names)
		disks = append(disks, disk)
		for name := range disk {
			installed = append(installed, name)
		}
	}

	ops := diffSkills(sourceDir, bundle, homes, disks, names, resolveDesiredSkills(selection, available), selected)

	installedSet := make(map[string]bool, len(installed))
	for _, n := range installed {
		installedSet[n] = true
	}
	installedNames := make([]string, 0, len(installedSet))
	for n := range installedSet {
		if containsString(names, n) {
			installedNames = append(installedNames, n)
		}
	}
	sort.Slice(installedNames, func(i, j int) bool { return compareStrings(installedNames[i], installedNames[j]) < 0 })

	hasAny := false
	for _, disk := range disks {
		if len(disk) > 0 {
			hasAny = true
			break
		}
	}

	state := "drift"
	switch {
	case !hasAny:
		state = "not-installed"
	case len(ops) == 0:
		state = "up-to-date"
	}

	return skillsStatus{
		State:     state,
		Ops:       ops,
		Available: available,
		Installed: installedNames,
		Targets: map[string][]string{
			"available": SkillTargetIDs,
			"selected":  selectedTargets,
		},
	}
}

func containsString(list []string, wanted string) bool {
	for _, item := range list {
		if item == wanted {
			return true
		}
	}
	return false
}

// uninstallSkills removes every managed BySpace skill directory across all managed agent homes
// (~/.agents/skills and ~/.claude/skills), mirroring node's uninstallSkills in operations.ts.
func uninstallSkills(sourceDir, userHome string, selection map[string]any, selectedTargets []string) (skillsStatus, error) {
	available := listBundledSkills(sourceDir)
	names := available
	homes := skillHomes(userHome)
	var ops []skillOp
	for _, name := range names {
		var present []string
		for _, h := range homes {
			if st, err := os.Stat(filepath.Join(h.Dir, name)); err == nil && st.IsDir() {
				present = append(present, h.ID)
			}
		}
		if len(present) > 0 {
			ops = append(ops, skillOp{Kind: "delete", Name: name, Targets: present})
		}
	}
	if len(ops) > 0 {
		if err := applySkillsStatus(sourceDir, userHome, skillsStatus{Ops: ops}); err != nil {
			return getSkillsStatus(sourceDir, userHome, selection, selectedTargets), err
		}
	}
	return getSkillsStatus(sourceDir, userHome, selection, selectedTargets), nil
}

// applySkillsStatus executes a previously computed plan, mirroring node's applySkills: the
// homes written are exactly the homes each op names.
func applySkillsStatus(sourceDir, userHome string, status skillsStatus) error {
	return applySkillOps(sourceDir, userHome, status.Ops, nil)
}

// Report degraded stock entries separately from failures that require rollback.
func applySkillOps(sourceDir, userHome string, ops []skillOp, report func(error)) error {
	dirs := make(map[string]string, len(SkillTargetIDs))
	for _, home := range skillHomes(userHome) {
		dirs[home.ID] = home.Dir
	}

	// Only confirmed removals stage whole directories. Installs and repairs
	// share their rollback transaction but touch individual files.
	var undo []func() error
	var backups []string
	rollback := func(cause error) error {
		for i := len(undo) - 1; i >= 0; i-- {
			if err := undo[i](); err != nil {
				cause = errors.Join(cause, fmt.Errorf("restore skill installation: %w", err))
			}
		}
		return cause
	}
	write := func(path string, data, previous []byte, mode os.FileMode) error {
		// Publish creates all missing parents. Undo only those directories,
		// deepest first, and only while empty, even when the first write fails.
		var created []string
		for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
			if _, err := os.Lstat(dir); !os.IsNotExist(err) || dir == filepath.Dir(dir) {
				break
			}
			created = append(created, dir)
		}
		if len(created) > 0 {
			undo = append(undo, func() error {
				for _, dir := range created {
					if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
						return err
					}
				}
				return nil
			})
		}
		if err := skills.Publish(path, data, previous, mode); err != nil {
			return err
		}
		undo = append(undo, func() error { return skills.Publish(path, previous, data, mode) })
		return nil
	}
	stageRemoval := func(path string) error {
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			return nil
		} else if err != nil {
			return err
		}
		backup, err := os.MkdirTemp(filepath.Dir(path), ".byspace-rollback-*")
		if err != nil {
			return err
		}
		original := filepath.Join(backup, "original")
		if err := os.Rename(path, original); err != nil {
			_ = os.Remove(backup)
			return err
		}
		backups = append(backups, backup)
		undo = append(undo, func() error {
			if err := os.Rename(original, path); err != nil {
				return fmt.Errorf("backup retained at %s: %w", original, err)
			}
			return os.Remove(backup)
		})
		return nil
	}

	for _, op := range ops {
		if op.Kind == "delete" {
			continue
		}
		for _, target := range op.Targets {
			dir, ok := dirs[target]
			if !ok {
				continue
			}
			if err := repairBySpaceSkill(sourceDir, dir, op.Name, write, report); err != nil {
				return rollback(fmt.Errorf("install skill %q for %s: %w", op.Name, target, err))
			}
		}
	}
	for _, op := range ops {
		if op.Kind != "delete" {
			continue
		}
		for _, target := range op.Targets {
			if dir, ok := dirs[target]; ok {
				if err := stageRemoval(filepath.Join(dir, op.Name)); err != nil {
					return rollback(err)
				}
			}
		}
	}
	for _, backup := range backups {
		_ = os.RemoveAll(backup)
	}
	return nil
}

// localSkillsSourceDir finds an on-disk `skills/` directory that does not need extraction.
func localSkillsSourceDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv("BYSPACE_SKILLS_DIR")); env != "" {
		info, err := os.Stat(env)
		if err != nil {
			return "", fmt.Errorf("BYSPACE_SKILLS_DIR %s is unavailable: %w", env, err)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("BYSPACE_SKILLS_DIR %s is not a directory", env)
		}
		return env, nil
	}
	if wd, err := os.Getwd(); err == nil {
		candidate := filepath.Join(wd, "skills")
		if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
			return candidate, nil
		}
	}
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), "skills")
		if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
			return candidate, nil
		}
	}
	return "", nil
}

// Embedded skills stay leased until Close releases them after the accepted
// skills commands have drained.
func (s *Server) resolveSkillsSourceDir() (string, error) {
	dir, err := localSkillsSourceDir()
	if err != nil {
		return "", fmt.Errorf("skills are unavailable: %w; fix the skills source and retry", err)
	}
	if dir != "" {
		return validateSkillsSourceDir(dir)
	}
	if s == nil {
		return "", errors.New("skills are unavailable: server is not initialized; retry after it starts")
	}
	lease := s.bundledSkillsLease()
	if lease == nil {
		return "", errors.New("skills are unavailable while the server is shutting down; retry after it starts")
	}
	dir, err = lease.dir()
	if err != nil {
		return "", fmt.Errorf("bundled skills are unavailable: %w; check temporary directory access and retry", err)
	}
	return validateSkillsSourceDir(dir)
}

func validateSkillsSourceDir(dir string) (string, error) {
	if _, err := os.ReadDir(dir); err != nil {
		return "", fmt.Errorf("cannot read skills directory %s: %w; check permissions and retry", dir, err)
	}
	if len(listBundledSkills(dir)) == 0 {
		return "", fmt.Errorf("skills directory %s contains no bundled skills; restore the skills bundle and retry", dir)
	}
	return dir, nil
}

func (s *Server) bundledSkillsLease() *bundledSkillsLease {
	s.embeddedSkillsMu.Lock()
	defer s.embeddedSkillsMu.Unlock()
	if s.embeddedSkillsClosed {
		return nil
	}
	if s.embeddedSkills == nil {
		s.embeddedSkills = defaultBundledSkills.acquire()
	}
	return s.embeddedSkills
}

func (s *Server) closeEmbeddedSkills() error {
	s.embeddedSkillsMu.Lock()
	if s.embeddedSkillsClosed {
		s.embeddedSkillsMu.Unlock()
		return nil
	}
	s.embeddedSkillsClosed = true
	lease := s.embeddedSkills
	s.embeddedSkills = nil
	s.embeddedSkillsMu.Unlock()
	if lease == nil {
		return nil
	}
	return lease.close()
}

// Check from the skill root down, before inspecting a referenced file.
func checkSkillParents(dir, rel string) error {
	for part := range strings.SplitSeq(filepath.Dir(rel), string(filepath.Separator)) {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("expected a directory at %s; move the conflicting path and retry", dir)
		}
	}
	return nil
}

// Restore missing bundled files without taking ownership of existing content.
// Check each directory on the way down so a local link cannot redirect writes.
func repairSkillFiles(source, dir string, write skillWriter, targets map[string]bool) error {
	return filepath.WalkDir(source, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil || rel == "." || rel == "SKILL.md" {
			return err
		}
		if targets != nil {
			if d.IsDir() || !targets[filepath.ToSlash(rel)] {
				return nil
			}
			if err := checkSkillParents(dir, rel); err != nil {
				return err
			}
		}
		target := filepath.Join(dir, rel)
		info, err := os.Lstat(target)
		if err == nil {
			if d.IsDir() && !info.IsDir() {
				return fmt.Errorf("expected a directory at %s; move the conflicting path and retry", target)
			}
			if !d.IsDir() && !info.Mode().IsRegular() {
				return fmt.Errorf("expected a regular file at %s; move the conflicting path and retry", target)
			}
			if !d.IsDir() && strings.HasSuffix(rel, ".md") {
				content, err := os.ReadFile(target)
				if err != nil || skills.InstructionBody(string(content)) == "" {
					return fmt.Errorf("unusable skill reference at %s; repair or move the file and retry", target)
				}
			}
			return nil
		}
		if !os.IsNotExist(err) {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return write(target, data, nil, 0o644)
	})
}

// AutoUpdateInstalledSkills repairs drift at startup, without destructive operations.
//
// Ported from autoUpdateInstalledSkills. The daemon ships the skills, so after an update every
// installed copy is stale until someone re-saves the selection — and the user has no reason to
// do that. Repairing on boot makes the shipped version the installed version.
//
// Call this from a daemon entry point, after New. It writes under the real user home, so a
// constructor or a test constructing a server must not trigger it.
//
// Removal is deliberately excluded: a managed directory can contain files the user put there,
// so deleting is an interactive operation that requires them to confirm a plan. Repairing is not.
func (s *Server) AutoUpdateInstalledSkills() {
	sourceDir, err := s.resolveSkillsSourceDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "skills auto-update unavailable: %v\n", err)
		return
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return
	}

	selection, targets := savedSkillsState(s.store.LoadDaemonConfig())
	status := getSkillsStatus(sourceDir, userHome, selection, targets)
	if err := repairSkills(sourceDir, userHome, status); err != nil {
		fmt.Fprintf(os.Stderr, "skills auto-update failed: %v\n", err)
	}
}

// Neither startup nor reconcile carries consent to remove a directory.
func repairSkills(sourceDir, userHome string, status skillsStatus) error {
	var failures []error
	report := func(err error) { failures = append(failures, err) }
	for _, op := range status.Ops {
		if op.Kind == "delete" {
			continue
		}
		// A conflict in one copy must not undo or prevent repairs to another.
		for _, target := range op.Targets {
			repair := skillOp{Kind: op.Kind, Name: op.Name, Targets: []string{target}}
			if err := applySkillOps(sourceDir, userHome, []skillOp{repair}, report); err != nil {
				report(err)
			}
		}
	}
	return errors.Join(failures...)
}

type skillWriter func(path string, data, previous []byte, mode os.FileMode) error

// Selecting a skill does not authorize replacing a user's directory. Only migrate
// known stock entry points, and publish the delegation link after its target.
func repairBySpaceSkill(sourceDir, targetDir, name string, write skillWriter, report func(error)) error {
	dir := filepath.Join(targetDir, name)
	if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
		return fmt.Errorf("expected a directory at %s; move the conflicting path and retry", dir)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	entry := filepath.Join(dir, "SKILL.md")
	source := filepath.Join(sourceDir, name)
	stock, err := os.ReadFile(filepath.Join(source, "SKILL.md"))
	if err != nil {
		return err
	}
	var unavailable []byte
	if name == "byspace" {
		unavailable = withoutDelegationLink(stock)
	}
	mode := os.FileMode(0o644)
	var installed []byte
	current := false
	if info, err := os.Lstat(entry); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("expected a regular file at %s; move the conflicting path and retry", entry)
		}
		installed, err = os.ReadFile(entry)
		if err != nil {
			return err
		}
		body := bytes.TrimSpace(skillMarkdownLF(installed))
		bundle := bytes.TrimSpace(skillMarkdownLF(stock))
		if skills.InstructionBody(string(installed)) == "" || (len(body) < len(bundle) && bytes.HasPrefix(bundle, body)) {
			return fmt.Errorf("unusable skill entry at %s; repair or move the file and retry", entry)
		}
		// The unavailable variant is written only to withdraw an existing stock link.
		// Preserve that relationship so a restored custom guide can reconnect.
		current = sameSkillMarkdown(installed, stock) || sameSkillMarkdown(installed, unavailable)
		if !current && !previousSkillEntry(name, installed) {
			targets := skills.LocalTargets(skills.InstructionBody(string(installed)))
			if name != "byspace" {
				return repairSkillFiles(source, dir, write, targets)
			}
			if targets["references/delegation.md"] {
				// We cannot withdraw a broken link from a user's entry.
				return ensureSkillReference(source, dir, true, write)
			}
			return nil
		}
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	if name == "byspace" {
		if err := ensureSkillReference(source, dir, current, write); err != nil {
			// Interactive saves must roll back. Only automatic repairs may
			// withdraw a stock link and report the conflict separately.
			if report == nil || installed == nil {
				return err
			}
			report(err)
			// A standalone older skill still works. Withdraw only a stock
			// link, and leave the conflicting file exactly as we found it.
			if !current {
				return nil
			}
			stock = unavailable
		}
	} else if err := repairSkillFiles(source, dir, write, nil); err != nil {
		return err
	}
	if sameSkillMarkdown(installed, stock) {
		return nil
	}
	return write(entry, stock, installed, mode)
}

// Derive the recoverable stock variant from the bundle, so the rest of the
// skill stays available and local edits to this variant are protected too.
func withoutDelegationLink(stock []byte) []byte {
	paragraphs := strings.Split(string(skillMarkdownLF(stock)), "\n\n")
	for i, paragraph := range paragraphs {
		if strings.Contains(paragraph, "references/delegation.md") {
			paragraphs[i] = "Delegation is unavailable. Resolve the conflict in the skill's references directory and update skills."
		}
	}
	return []byte(strings.Join(paragraphs, "\n\n"))
}

type delegationConflict string

func (path delegationConflict) Error() string {
	return "delegation is unavailable: repair or move the conflicting path at " + string(path) + " and retry"
}

// Keep a working custom reference on an already linked skill. Only introduce
// a new link when we can verify its target against the bundle.
func ensureSkillReference(source, dir string, linked bool, write skillWriter) error {
	refs := filepath.Join(dir, "references")
	if info, err := os.Lstat(refs); !os.IsNotExist(err) && (err != nil || !info.IsDir()) {
		return delegationConflict(refs)
	}
	ref := filepath.Join(refs, "delegation.md")
	stock, err := os.ReadFile(filepath.Join(source, "references", "delegation.md"))
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(stock)) == 0 {
		return fmt.Errorf("empty bundled delegation reference in %s", source)
	}
	info, err := os.Lstat(ref)
	if os.IsNotExist(err) {
		if err := write(ref, stock, nil, 0o644); err != nil {
			return fmt.Errorf("cannot install %s; check write access and retry: %w", ref, err)
		}
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return delegationConflict(ref)
	}
	installed, err := os.ReadFile(ref)
	if err != nil || skills.InstructionBody(string(installed)) == "" {
		return delegationConflict(ref)
	}
	if skills.PreviousDelegation(string(installed)) && !sameSkillMarkdown(installed, stock) {
		return write(ref, stock, installed, info.Mode().Perm())
	}
	// A partial copy of the bundled guide (even just its heading) is not
	// a working custom policy. Ignore line endings and trailing whitespace.
	guide := bytes.TrimSpace(skillMarkdownLF(installed))
	bundle := bytes.TrimSpace(skillMarkdownLF(stock))
	if len(guide) < len(bundle) && bytes.HasPrefix(bundle, guide) {
		return delegationConflict(ref)
	}
	if !linked && !sameSkillMarkdown(installed, stock) {
		return delegationConflict(ref)
	}
	return nil
}

func sameSkillMarkdown(installed, stock []byte) bool {
	return len(stock) != 0 && bytes.Equal(skillMarkdownLF(installed), skillMarkdownLF(stock))
}

func skillMarkdownLF(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
}

// SHA-256 of earlier shipped SKILL.md files, allowing Windows checkouts.
func previousSkillEntry(name string, data []byte) bool {
	digest := fmt.Sprintf("%x", sha256.Sum256(skillMarkdownLF(data)))
	switch name {
	case "byspace":
		return digest == "7d3ec365580dcce18abe5cc306d0e193066792a047ae352b5b8b87089c7d296a" ||
			digest == "31646b96f39c0990a26ec612998afd41f63747805f2298396b86cb50d0dc3c66" ||
			digest == "fc1888f09fa0e69259dca73c48bfae05a447b5df1ceaf4f698cebc50f924b803" ||
			digest == "52e2865818f336285a37c08c3a8719f6235e02024007398ca32f01c973515d3e"
	case "byspace-advisor":
		return digest == "60600b50c99ff373ea5f564fa9997885caf0f466cb0ace80b81b873e0e809d11"
	case "byspace-committee":
		return digest == "f63302104efdebcf1bd4c70c5c837f288f66c6cbbc8b2495468c842074b3d13f"
	case "byspace-handoff":
		return digest == "0e23fd08d80ecd0ffc10ec880ff8818cee9edd6c748d6c3371747020ba8e5592"
	case "byspace-chief":
		return digest == "fb77fbde579c3b30870df3f422009205bc86956f0daa1a535ec8469d979b82d7" ||
			digest == "4f6d87c34c7de898d69c95fef053e926d4b7b919a8f7f56810394c05f53e0930" ||
			digest == "d7256a9bd192ff9ab5248ca558874dc18442b53d10237fe2454e3cd9191ce5e1" ||
			digest == "5813399d546c08f1cfb498c99673d49136553a97a38cd93db43d7a233ed7cf5d" ||
			digest == "1cdf8bd098b0f0c0f1dad1592162b32a70a509c272275f03aa52383a60f7238f"
	}
	return false
}

// unconfirmedRemovals lists the managed skills a save would delete without the user having agreed to it.
//
// Ported from the controller's confirmation loop. Narrowing the install targets drops the copies in the homes that
// were removed, and those directories can hold files the user put there — so the daemon names what it would destroy
// and waits. Answering with `confirmedRemovals` is the caller saying yes to exactly this list.
//
// Returns the names in a stable order: the client shows them in the question, and a shifting order across two saves
// reads as a different question.
func unconfirmedRemovals(ops []skillOp, confirmed []string) []string {
	if len(ops) == 0 {
		return nil
	}
	agreed := make(map[string]bool, len(confirmed))
	for _, name := range confirmed {
		agreed[name] = true
	}
	removals := make([]string, 0, len(ops))
	for _, op := range ops {
		if op.Kind != "delete" {
			continue
		}
		if agreed[op.Name] {
			continue
		}
		removals = append(removals, op.Name)
	}
	sort.Strings(removals)
	return removals
}

// defaultSkillSelection is what a home that never chose reports: no skills.
//
// Installation is always an explicit choice. A daemon-start default that installed the reference
// skill wrote into the shared user home, so an uninstall on one host came back whenever another
// daemon home (dev, a test, a fresh checkout) started. The first install opens the picker with
// nothing selected; `byspace` is recommended, not installed.
func defaultSkillSelection() map[string]any {
	return map[string]any{"mode": "custom", "skills": []any{}}
}

// savedSkillsState is the selection and targets the daemon has committed.
//
// Split out because a save that fails must not change it: the persisted record is what the next status read reports, so
// writing it before the copy succeeds leaves the daemon claiming a selection it never installed. The client shows exactly
// that recording back, which turns a failed save into "the selection changed and nothing happened".
func savedSkillsState(config map[string]any) (map[string]any, []string) {
	selection := defaultSkillSelection()
	if config != nil {
		if raw, ok := config["skillsSelection"].(map[string]any); ok && len(raw) > 0 {
			selection = raw
		}
	}
	return selection, readSkillTargets(config)
}

// readSkillTargets reads the saved install targets, defaulting to every target the daemon can write.
func readSkillTargets(config map[string]any) []string {
	if config != nil {
		if raw, ok := config["skillTargets"].([]any); ok && len(raw) > 0 {
			out := make([]string, 0, len(raw))
			for _, entry := range raw {
				if text, ok := entry.(string); ok && text != "" {
					out = append(out, text)
				}
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	return append([]string(nil), SkillTargetIDs...)
}
