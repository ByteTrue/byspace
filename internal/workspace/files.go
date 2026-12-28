package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const AccessOutsideWorkspaceErr = "Access outside of workspace is not allowed"

type Entry struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Kind       string `json:"kind"` // "file" | "directory"
	Size       int64  `json:"size"`
	ModifiedAt string `json:"modifiedAt"`
}

type DirectoryListing struct {
	Path    string  `json:"path"`
	Entries []Entry `json:"entries"`
}

type FileContent struct {
	Path        string `json:"path"`
	Kind        string `json:"kind"`     // "text" | "image" | "binary"
	Encoding    string `json:"encoding"` // "utf-8" | "base64" | "none"
	Content     string `json:"content,omitempty"`
	MimeType    string `json:"mimeType,omitempty"`
	Size        int64  `json:"size"`
	ModifiedAt  string `json:"modifiedAt"`
	Revision    string `json:"revision"`
	ImageDigest string `json:"imageDigest,omitempty"`
}

type FileVersion struct {
	Status string `json:"status"` // "ready" | "missing" | "error"
	Cwd    string `json:"cwd"`
	Path   string `json:"path"`
	// Size is always sent: an empty file is size 0, and the protocol requires the number on a
	// ready version. With omitempty an empty file's version failed validation and the file pane
	// never loaded it.
	Size       int64  `json:"size"`
	ModifiedAt string `json:"modifiedAt,omitempty"`
	Revision   string `json:"revision,omitempty"`
	Error      string `json:"error,omitempty"`
}

type FileWriteResult struct {
	Status     string `json:"status"` // "written" | "conflict" | "error"
	ModifiedAt string `json:"modifiedAt,omitempty"`
	// Always sent, like FileVersion.Size: saving an emptied file is a write of size 0.
	Size     int64        `json:"size"`
	Revision string       `json:"revision,omitempty"`
	Version  *FileVersion `json:"version,omitempty"`
	Error    string       `json:"error,omitempty"`
}

var imageMimeByExt = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".svg":  "image/svg+xml",
}

// scopedPath keeps the Explorer name, the entry being mutated, and the
// location used for content I/O distinct. Both filesystem names are relative
// to the same open workspace. The caller must close root.
type scopedPath struct {
	root    *os.Root
	display string
	entry   string
	target  string
}

func resolveScopedPath(root, rel string) (scopedPath, error) {
	return openScopedPath(root, rel, false)
}

// Only deletion may operate on a dangling final link. A missing target is
// never a usable content path, and a parent must always resolve normally.
func openScopedPath(root, rel string, allowDanglingLink bool) (scopedPath, error) {
	if strings.TrimSpace(rel) == "" {
		rel = "."
	}
	if !filepath.IsLocal(rel) || root == "" {
		return scopedPath{}, errors.New(AccessOutsideWorkspaceErr)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return scopedPath{}, err
	}
	dir, err := os.OpenRoot(absRoot)
	if err != nil {
		return scopedPath{}, err
	}
	p, err := resolveWorkspaceEntry(dir, filepath.Clean(rel))
	if err == nil {
		return p, nil
	}
	if allowDanglingLink && p.entry != "" && os.IsNotExist(err) {
		_, linkErr := dir.Readlink(p.entry)
		if linkErr == nil {
			return p, nil
		}
		err = linkErr
	}
	dir.Close()
	return scopedPath{}, err
}

func resolveWorkspaceEntry(dir *os.Root, rel string) (scopedPath, error) {
	p := scopedPath{root: dir, display: filepath.ToSlash(rel), entry: ".", target: "."}
	if rel == "." {
		return p, nil
	}
	canonical, err := canonicalWorkspacePath(dir.Name())
	if err != nil {
		return scopedPath{}, err
	}
	parent, err := workspaceRelative(canonical, filepath.Dir(rel))
	if err != nil {
		return scopedPath{}, err
	}
	p.entry = filepath.Join(parent, filepath.Base(rel))
	p.target, err = workspaceRelative(canonical, p.entry)
	return p, err
}

// Resolve absolute in-workspace links before using os.Root, which only
// follows relative links. A new entry can have missing parents. Only append
// genuinely absent components, never a link whose target failed to resolve.
func workspaceRelative(root, rel string) (string, error) {
	if rel == "." {
		return ".", nil
	}
	probe := filepath.Join(root, rel)
	var suffix string
	for {
		real, err := canonicalWorkspacePath(probe)
		if err == nil {
			local, err := filepath.Rel(root, real)
			if err != nil || !filepath.IsLocal(local) {
				return "", errors.New(AccessOutsideWorkspaceErr)
			}
			return filepath.Join(local, suffix), nil
		}
		if !os.IsNotExist(err) || probe == root {
			return "", err
		}
		_, statErr := os.Lstat(probe)
		if statErr == nil {
			return "", err
		}
		if !os.IsNotExist(statErr) {
			return "", statErr
		}
		suffix = filepath.Join(filepath.Base(probe), suffix)
		probe = filepath.Dir(probe)
	}
}

func fileRevision(info os.FileInfo) string {
	return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
}

// ListDirectory lists entries inside a workspace directory, sorted directories-first then alphabetically.
func ListDirectory(root, relPath string) (*DirectoryListing, error) {
	p, err := resolveScopedPath(root, relPath)
	if err != nil {
		return nil, err
	}
	defer p.root.Close()
	normalizedRel := p.display
	info, err := p.root.Stat(p.target)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("path is not a directory")
	}

	dirEntries, err := fs.ReadDir(p.root.FS(), filepath.ToSlash(p.target))
	if err != nil {
		return nil, err
	}

	entries := make([]Entry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		fi, err := de.Info()
		if err != nil {
			continue
		}
		kind := "file"
		var size int64 = fi.Size()
		if de.IsDir() {
			kind = "directory"
			size = 0
		}
		entryRel := name
		if normalizedRel != "." && normalizedRel != "" {
			entryRel = normalizedRel + "/" + name
		}
		entries = append(entries, Entry{
			Name:       name,
			Path:       entryRel,
			Kind:       kind,
			Size:       size,
			ModifiedAt: fi.ModTime().UTC().Format(time.RFC3339Nano),
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Kind != entries[j].Kind {
			return entries[i].Kind == "directory"
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	return &DirectoryListing{
		Path:    normalizedRel,
		Entries: entries,
	}, nil
}

// ReadFile reads a workspace file for the file explorer.
func ReadFile(root, relPath string) (*FileContent, error) {
	return ReadFileWithLimit(root, relPath, 0)
}

var ErrFileTooLarge = errors.New("File is too large to display")

// ReadFileWithLimit accepts absolute preview paths as well as workspace-relative paths.
// A non-positive limit means no size limit.
func ReadFileWithLimit(root, relPath string, maxBytes int) (*FileContent, error) {
	return ReadFileIfImageChanged(root, relPath, maxBytes, "")
}

// ReadFileIfImageChanged omits image bytes only after checking scope, size and actual
// contents. The editor revision (size and mtime) can survive a same-size rewrite.
func ReadFileIfImageChanged(root, relPath string, maxBytes int, ifImageDigest string) (*FileContent, error) {
	if filepath.IsAbs(relPath) {
		absRoot, err := filepath.Abs(root)
		if err != nil {
			return nil, err
		}
		relPath, err = filepath.Rel(absRoot, relPath)
		if err != nil {
			return nil, errors.New(AccessOutsideWorkspaceErr)
		}
	}
	p, err := resolveScopedPath(root, relPath)
	if err != nil {
		return nil, err
	}
	defer p.root.Close()
	normalizedRel := p.display
	info, err := p.root.Stat(p.target)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		// The message is user-visible: the file pane shows it verbatim when a tab's path became a directory. It is
		// worded for that reader, not for a log.
		return nil, errors.New("Requested path is not a file")
	}

	if maxBytes > 0 && info.Size() > int64(maxBytes) {
		return nil, ErrFileTooLarge
	}
	raw, err := p.root.ReadFile(p.target)
	if err != nil {
		return nil, err
	}

	modAt := info.ModTime().UTC().Format(time.RFC3339Nano)
	rev := fileRevision(info)
	ext := strings.ToLower(filepath.Ext(p.display))

	if mime, ok := imageMimeByExt[ext]; ok {
		if maxBytes > 0 && len(raw) > maxBytes {
			return nil, ErrFileTooLarge
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(raw))
		image := &FileContent{
			ImageDigest: digest,
			Path:        normalizedRel,
			Kind:        "image",
			Encoding:    "none",
			MimeType:    mime,
			Size:        int64(len(raw)),
			ModifiedAt:  modAt,
			Revision:    rev,
		}
		if ifImageDigest != digest {
			image.Encoding = "base64"
			image.Content = base64.StdEncoding.EncodeToString(raw)
		}
		return image, nil
	}

	sample := raw
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) != -1 || !utf8.Valid(sample) {
		return &FileContent{
			Path:       normalizedRel,
			Kind:       "binary",
			Encoding:   "none",
			MimeType:   "application/octet-stream",
			Size:       info.Size(),
			ModifiedAt: modAt,
			Revision:   rev,
		}, nil
	}

	mime := "text/plain"
	if ext == ".json" {
		mime = "application/json"
	}
	return &FileContent{
		Path:       normalizedRel,
		Kind:       "text",
		Encoding:   "utf-8",
		Content:    string(raw),
		MimeType:   mime,
		Size:       info.Size(),
		ModifiedAt: modAt,
		Revision:   rev,
	}, nil
}

// StatFileVersion returns the current FileVersion metadata for optimistic concurrency checks.
func StatFileVersion(root, relPath string) FileVersion {
	p, err := resolveScopedPath(root, relPath)
	if err != nil {
		return FileVersion{Status: "error", Cwd: root, Path: relPath, Error: err.Error()}
	}
	defer p.root.Close()
	normalizedRel := p.display
	info, err := p.root.Stat(p.target)
	if err != nil {
		if os.IsNotExist(err) {
			return FileVersion{Status: "missing", Cwd: root, Path: normalizedRel}
		}
		return FileVersion{Status: "error", Cwd: root, Path: normalizedRel, Error: err.Error()}
	}
	if info.IsDir() {
		// A directory where a file used to be is a state the pane has to report, not one it should paper over as
		// "ready" with a zero size.
		return FileVersion{Status: "error", Cwd: root, Path: normalizedRel, Error: "Requested path is not a file"}
	}
	return FileVersion{
		Status:     "ready",
		Cwd:        root,
		Path:       normalizedRel,
		Size:       info.Size(),
		ModifiedAt: info.ModTime().UTC().Format(time.RFC3339Nano),
		Revision:   fileRevision(info),
	}
}

// WriteFile writes text content to a workspace file with optional optimistic concurrency checks.
func WriteFile(root, relPath, content, expectedModifiedAt, expectedRevision string) FileWriteResult {
	p, err := resolveScopedPath(root, relPath)
	if err != nil {
		return FileWriteResult{Status: "error", Error: err.Error()}
	}
	defer p.root.Close()
	normalizedRel := p.display

	if info, err := p.root.Stat(p.target); err == nil {
		curRev := fileRevision(info)
		curMod := info.ModTime().UTC().Format(time.RFC3339Nano)
		if expectedRevision != "" && expectedRevision != curRev {
			ver := StatFileVersion(root, normalizedRel)
			return FileWriteResult{Status: "conflict", Version: &ver}
		} else if expectedRevision == "" && expectedModifiedAt != "" && expectedModifiedAt != curMod {
			ver := StatFileVersion(root, normalizedRel)
			return FileWriteResult{Status: "conflict", Version: &ver}
		}
	}

	if err := p.root.WriteFile(p.target, []byte(content), 0o644); err != nil {
		return FileWriteResult{Status: "error", Error: err.Error()}
	}
	info, err := p.root.Stat(p.target)
	if err != nil {
		return FileWriteResult{Status: "error", Error: err.Error()}
	}
	return FileWriteResult{
		Status:     "written",
		ModifiedAt: info.ModTime().UTC().Format(time.RFC3339Nano),
		Size:       info.Size(),
		Revision:   fileRevision(info),
	}
}

// errEntryExists means the target name is taken. Callers turn it into the message the app shows,
// so it has to be distinguishable from any other filesystem failure.
var errEntryExists = errors.New("entry already exists")

// ErrEntryExists reports a name collision so the daemon can name the entry in its reply.
//
// The app matches on the message ("README.md" already exists), and only the caller knows the name
// the user typed, so the sentinel has to travel instead of a formatted string.
func ErrEntryExists(err error) bool { return errors.Is(err, errEntryExists) }

// ErrEntryMissing reports a source that is gone.
func ErrEntryMissing(err error) bool { return errors.Is(err, errEntryMissing) }

// CreateEntry creates a new file or directory inside parentPath.
func CreateEntry(root, parentPath, name, kind string) (string, error) {
	if name == "." || name == ".." || strings.TrimSpace(name) == "" || strings.ContainsAny(name, `/\`) {
		return "", errors.New("invalid entry name")
	}
	rel := name
	if parentPath != "" && parentPath != "." {
		rel = filepath.ToSlash(filepath.Join(parentPath, name))
	}
	p, err := resolveScopedPath(root, rel)
	if err != nil {
		return "", err
	}
	defer p.root.Close()
	normalizedRel := p.display
	if _, err := p.root.Lstat(p.entry); err == nil {
		return "", errEntryExists
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if kind == "directory" {
		if err := p.root.MkdirAll(p.entry, 0o755); err != nil {
			return "", err
		}
	} else {
		if err := p.root.MkdirAll(filepath.Dir(p.entry), 0o755); err != nil {
			return "", err
		}
		file, err := p.root.OpenFile(p.entry, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return "", err
		}
		if err := file.Close(); err != nil {
			return "", err
		}
	}
	return normalizedRel, nil
}

// errEntryMissing means the source disappeared under the editor.
var errEntryMissing = errors.New("file or folder no longer exists")

// RenameEntry renames a file or directory within the same parent directory.
//
// A taken name has to be reported before the rename: os.Rename replaces the target on POSIX, so
// without the check renaming onto an existing file silently destroys it.
func RenameEntry(root, relPath, newName string) (string, error) {
	trimmed := strings.TrimSpace(newName)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return "", errors.New("invalid name")
	}
	if strings.ContainsAny(trimmed, `/\\`) {
		return "", errors.New("name cannot contain path separators")
	}
	p, err := resolveScopedPath(root, relPath)
	if err != nil {
		return "", err
	}
	defer p.root.Close()
	normSrc := p.display
	if p.target == "." {
		return "", errors.New("cannot rename workspace root")
	}
	if _, err := p.root.Lstat(p.entry); err != nil {
		if os.IsNotExist(err) {
			return "", errEntryMissing
		}
		return "", err
	}
	normDst := path.Join(path.Dir(normSrc), trimmed)
	dst := filepath.Join(filepath.Dir(p.entry), trimmed)
	if normSrc == normDst {
		return normDst, nil
	}
	if _, err := p.root.Lstat(dst); err == nil {
		return "", errEntryExists
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := p.root.Rename(p.entry, dst); err != nil {
		return "", err
	}
	return normDst, nil
}

// DeleteEntry removes a file or directory inside the workspace.
func DeleteEntry(root, relPath string) error {
	p, err := openScopedPath(root, relPath, true)
	if err != nil {
		return err
	}
	defer p.root.Close()
	if p.target == "." {
		return errors.New("cannot delete workspace root")
	}
	if p.target == "" {
		return p.root.Remove(p.entry)
	}
	return p.root.RemoveAll(p.entry)
}

// DuplicateEntry copies a file or directory next to itself with a " copy" suffix.
//
// The name is not a detail: the app offers the duplicate under the suffixed name and the folder case has to
// recurse, so `DuplicateEntry` cannot be the single-file shortcut it used to be. Numbered suffixes exist
// because duplicating twice in a row is normal, and overwriting the first copy silently loses work.
func DuplicateEntry(root, relPath string) (string, error) {
	p, err := resolveScopedPath(root, relPath)
	if err != nil {
		return "", err
	}
	defer p.root.Close()
	normSrc := p.display
	if p.target == "." {
		return "", errors.New("Cannot duplicate the workspace root")
	}
	info, err := p.root.Lstat(p.entry)
	if err != nil {
		if os.IsNotExist(err) {
			return "", errors.New("File or folder no longer exists")
		}
		return "", err
	}

	ext := ""
	if !info.IsDir() {
		ext = filepath.Ext(p.entry)
	}
	base := strings.TrimSuffix(filepath.Base(normSrc), ext)
	relDir := path.Dir(normSrc)
	var dst, normDst string
	for copyNumber := 1; ; copyNumber++ {
		suffix := " copy"
		if copyNumber > 1 {
			suffix = fmt.Sprintf(" copy %d", copyNumber)
		}
		name := base + suffix + ext
		normDst = path.Join(relDir, name)
		dst = filepath.Join(filepath.Dir(p.entry), name)
		if _, statErr := p.root.Lstat(dst); statErr != nil {
			if os.IsNotExist(statErr) {
				break
			}
			return "", statErr
		}
	}

	if err := copyEntryTree(p.root, p.entry, dst, info); err != nil {
		return "", err
	}
	return normDst, nil
}

// copyEntryTree copies a file, symlink, or directory tree, preserving modes and timestamps.
func copyEntryTree(root *os.Root, src, dst string, info os.FileInfo) error {
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err := root.Readlink(src)
		if err != nil {
			return err
		}
		return root.Symlink(target, dst)
	case info.IsDir():
		if err := root.MkdirAll(dst, info.Mode().Perm()); err != nil {
			return err
		}
		entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(src))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			childInfo, err := entry.Info()
			if err != nil {
				return err
			}
			if err := copyEntryTree(root, filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name()), childInfo); err != nil {
				return err
			}
		}
		return root.Chtimes(dst, info.ModTime(), info.ModTime())
	default:
		raw, err := root.ReadFile(src)
		if err != nil {
			return err
		}
		if err := root.WriteFile(dst, raw, info.Mode().Perm()); err != nil {
			return err
		}
		return root.Chtimes(dst, info.ModTime(), info.ModTime())
	}
}
