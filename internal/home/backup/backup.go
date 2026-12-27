// Package backup maintains rolling, content-deduplicated snapshots of core
// $BYSPACE_HOME data under $BYSPACE_HOME/backups/ so a corrupt or accidentally
// deleted config, registry, or schedule can be recovered immediately.
package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
)

const (
	MaxBackups     = 10
	BackupInterval = 6 * time.Hour
	hashStampFile  = ".last-sha256"
)

type coreEntry struct {
	name string
	data []byte
}

// Snapshot creates a new .tar.gz backup in $BYSPACE_HOME/backups/ if at least one
// core file exists and the combined SHA-256 of the core data changed since the
// last snapshot. Keeps the newest MaxBackups archives.
func Snapshot(homeDir string) (archivePath string, created bool, err error) {
	return snapshot(homeDir, func(read func() error) error { return read() })
}

func readEntries(homeDir string) ([]coreEntry, error) {
	if _, err := os.Lstat(filepath.Join(homeDir, home.LabelCommitFile)); err == nil {
		return nil, fmt.Errorf("backup: unfinished label commit")
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	var entries []coreEntry
	for _, name := range home.CoreFiles() {
		data, ok, readErr := readCoreFile(homeDir, name)
		if readErr != nil {
			return nil, readErr
		}
		if !ok {
			continue
		}
		entries = append(entries, coreEntry{name: name, data: data})
	}
	scheduleEntries, err := collectScheduleEntries(homeDir)
	if err != nil {
		return nil, err
	}
	return append(entries, scheduleEntries...), nil
}

func snapshot(homeDir string, transaction func(func() error) error) (archivePath string, created bool, err error) {
	if homeDir == "" {
		return "", false, nil
	}
	var entries []coreEntry
	err = transaction(func() error {
		var readErr error
		entries, readErr = readEntries(homeDir)
		return readErr
	})
	if err != nil {
		return "", false, err
	}
	if len(entries) == 0 {
		return "", false, nil
	}
	slices.SortFunc(entries, func(a, b coreEntry) int {
		return strings.Compare(a.name, b.name)
	})

	hasher := sha256.New()
	for _, e := range entries {
		_, _ = hasher.Write([]byte(e.name))
		_, _ = hasher.Write([]byte{0})
		_, _ = hasher.Write(e.data)
		_, _ = hasher.Write([]byte{0})
	}
	digest := hex.EncodeToString(hasher.Sum(nil))
	backupDir := filepath.Join(homeDir, "backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return "", false, err
	}
	stampPath := filepath.Join(backupDir, hashStampFile)
	if prev, readErr := os.ReadFile(stampPath); readErr == nil && strings.TrimSpace(string(prev)) == digest {
		return "", false, nil
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	now := time.Now().UTC()
	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e.name,
			Typeflag: tar.TypeReg,
			Mode:     0o600,
			Size:     int64(len(e.data)),
			ModTime:  now,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return "", false, err
		}
		if _, err := tw.Write(e.data); err != nil {
			return "", false, err
		}
	}
	if err := tw.Close(); err != nil {
		return "", false, err
	}
	if err := gz.Close(); err != nil {
		return "", false, err
	}

	fileName := fmt.Sprintf("byspace-backup-%s-%s.tar.gz", now.Format("20060102-150405"), digest[:8])
	archivePath = filepath.Join(backupDir, fileName)
	if err := home.WriteAtomic(archivePath, buf.Bytes(), 0o600); err != nil {
		return "", false, err
	}
	if err := home.WriteAtomic(stampPath, []byte(digest+"\n"), 0o600); err != nil {
		return "", false, err
	}
	pruneOldBackups(backupDir, MaxBackups)
	return archivePath, true, nil
}

// List returns the paths of existing backup archives in $BYSPACE_HOME/backups/, newest first.
func List(homeDir string) []string {
	if homeDir == "" {
		return nil
	}
	matches, _ := filepath.Glob(filepath.Join(homeDir, "backups", "byspace-backup-*.tar.gz"))
	slices.Sort(matches)
	slices.Reverse(matches)
	return matches
}

// Restore unpacks archivePath back into homeDir, writing only the allowed core
// data paths at their real relative locations. Other archive entries are ignored.
// Each replacement is atomic; a later error does not undo earlier replacements.
func Restore(homeDir, archivePath string) error {
	if homeDir == "" {
		return fmt.Errorf("restore: empty home directory")
	}
	raw, err := os.ReadFile(archivePath)
	if err != nil {
		return err
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	var entries []coreEntry
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		name, ok := canonicalCorePath(hdr.Name)
		if !ok {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		entries = append(entries, coreEntry{name: name, data: data})
	}
	for _, e := range entries {
		if err := ensureRestorePathAllowed(homeDir, e.name); err != nil {
			return err
		}
		target := filepath.Join(homeDir, filepath.FromSlash(e.name))
		if err := home.WriteAtomic(target, e.data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// StartPeriodic runs an immediate Snapshot and then snapshots every BackupInterval until ctx ends.
func StartPeriodic(ctx context.Context, homeDir string, transaction func(func() error) error) {
	if homeDir == "" {
		return
	}
	run := func() {
		if _, _, err := snapshot(homeDir, transaction); err != nil {
			slog.Warn("snapshot failed", "error", err)
		}
	}
	run()
	ticker := time.NewTicker(BackupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}

func pruneOldBackups(backupDir string, keep int) {
	matches, _ := filepath.Glob(filepath.Join(backupDir, "byspace-backup-*.tar.gz"))
	if len(matches) <= keep {
		return
	}
	slices.Sort(matches)
	for _, old := range matches[:len(matches)-keep] {
		_ = os.Remove(old)
	}
}

// readCoreFile reads a core file only when every component under homeDir is a
// real directory and the final component is a regular file, never a symlink.
func readCoreFile(homeDir, rel string) ([]byte, bool, error) {
	parts := strings.Split(rel, "/")
	cur := homeDir
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, false, nil
			}
			return nil, false, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, false, nil
		}
		if i < len(parts)-1 {
			if !info.IsDir() {
				return nil, false, nil
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return nil, false, nil
		}
	}
	data, err := os.ReadFile(filepath.Join(homeDir, filepath.FromSlash(rel)))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return data, true, nil
}

func collectScheduleEntries(homeDir string) ([]coreEntry, error) {
	dirPath := filepath.Join(homeDir, home.SchedulesDir)
	info, err := os.Lstat(dirPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, nil
	}
	dirEntries, err := os.ReadDir(dirPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []coreEntry
	for _, de := range dirEntries {
		name := de.Name()
		if !isScheduleFileName(name) {
			continue
		}
		rel := home.SchedulesDir + "/" + name
		data, ok, readErr := readCoreFile(homeDir, rel)
		if readErr != nil {
			return nil, readErr
		}
		if !ok {
			continue
		}
		out = append(out, coreEntry{name: rel, data: data})
	}
	slices.SortFunc(out, func(a, b coreEntry) int {
		return strings.Compare(a.name, b.name)
	})
	return out, nil
}

func isScheduleFileName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.ContainsAny(name, `/\`) || !strings.HasSuffix(name, ".json") {
		return false
	}
	return true
}

// canonicalCorePath validates an archive entry name against the restore
// allowlist, returning the canonical slash-separated relative path.
func canonicalCorePath(name string) (string, bool) {
	if name == "" || strings.Contains(name, `\`) || strings.HasPrefix(name, "/") {
		return "", false
	}
	if path.Clean(name) != name || name == "." || name == ".." || strings.HasPrefix(name, "../") {
		return "", false
	}
	if slices.Contains(home.CoreFiles(), name) {
		return name, true
	}
	if rest, ok := strings.CutPrefix(name, home.SchedulesDir+"/"); ok && isScheduleFileName(rest) {
		return name, true
	}
	return "", false
}

// ensureRestorePathAllowed refuses to restore through a symlinked parent
// directory. A symlink at the final path is replaced by the atomic rename
// instead of being followed, so its target stays untouched.
func ensureRestorePathAllowed(homeDir, rel string) error {
	parts := strings.Split(rel, "/")
	cur := homeDir
	for i := 0; i < len(parts)-1; i++ {
		cur = filepath.Join(cur, filepath.FromSlash(parts[i]))
		info, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("restore: refusing to write %s through symlink", rel)
		}
		if !info.IsDir() {
			return fmt.Errorf("restore: %s parent is not a directory", rel)
		}
	}
	return nil
}
