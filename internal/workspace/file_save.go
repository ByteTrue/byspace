package workspace

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// WriteFile keeps explicit, unconditional writes available to callers creating
// a file. An editor save always supplies a revision or the legacy mtime.
func WriteFile(root, relPath, content, expectedModifiedAt, expectedRevision string) FileWriteResult {
	return saveFile(root, relPath, content, expectedModifiedAt, expectedRevision, saveOps{write: (*os.File).WriteString, rename: (*os.Root).Rename})
}

type saveOps struct {
	write  func(*os.File, string) (int, error)
	rename func(*os.Root, string, string) error
}

func saveError(err error) FileWriteResult {
	return FileWriteResult{Status: "error", Error: err.Error()}
}

func savedFile(info os.FileInfo, content string) FileWriteResult {
	sum := sha256.Sum256([]byte(content))
	return FileWriteResult{Status: "written", Size: info.Size(), ModifiedAt: info.ModTime().UTC().Format(time.RFC3339Nano), Revision: fileRevision(info, sum[:])}
}

// Serialize the final check and rename for simultaneous saves in this daemon.
// A fixed set of locks avoids retaining names. Aliases of the same resolved
// file share a bucket even when opened from different workspace roots.
var fileSaveLocks [256]sync.Mutex

const maxEditableBytes = 1 << 20

var errTooLargeToEdit = errors.New("File is too large to edit")
var errBinaryText = errors.New("Binary files cannot be edited")

func checkEditableText(content string) error {
	if len(content) > maxEditableBytes {
		return errTooLargeToEdit
	}

	if !utf8.ValidString(content) {
		return errBinaryText
	}
	controls := countControls(content)
	if controls < 0 || controls*10 > len(content)*3 {
		return errBinaryText
	}
	return nil
}

func countControls[T string | []byte](content T) int {
	// The editor permits up to 30% control bytes, excluding tab, CR and LF.
	controls := 0
	for i := 0; i < len(content); i++ {
		b := content[i]
		switch b {
		case 0:
			return -1
		case '\t', '\r', '\n':
			continue
		}
		if b < 32 || b == 127 {
			controls++
		}
	}
	return controls
}

func saveFile(root, relPath, content, expectedModifiedAt, expectedRevision string, ops saveOps) FileWriteResult {
	if err := checkEditableText(content); err != nil {
		return saveError(err)
	}
	p, err := resolveScopedPath(root, relPath)
	if err != nil {
		return saveError(err)
	}
	defer p.root.Close()
	key := sha256.Sum256([]byte(strings.ToLower(filepath.Base(p.target))))
	lock := &fileSaveLocks[key[0]]
	if expectedRevision == "" && expectedModifiedAt == "" {
		lock.Lock()
		defer lock.Unlock()
		if v, _ := p.version(root, forEdit); v.Status == "error" {
			return FileWriteResult{Status: "error", Error: v.Error}
		}
		if err := p.root.WriteFile(p.target, []byte(content), 0o644); err != nil {
			return saveError(err)
		}
		info, err := p.root.Stat(p.target)
		if err != nil {
			return saveError(err)
		}
		return savedFile(info, content)
	}

	v, original := p.version(root, forEdit)
	if v.Status == "error" {
		return FileWriteResult{Status: "error", Error: v.Error}
	}
	matches := v.ModifiedAt == expectedModifiedAt
	if expectedRevision != "" {
		matches = v.Revision == expectedRevision
	}
	if v.Status != "ready" || !matches {
		return FileWriteResult{Status: "conflict", Version: &v}
	}

	// Replacing a directory entry must still require permission to write the file.
	writable, err := p.root.OpenFile(p.target, os.O_WRONLY, 0)
	if os.IsNotExist(err) {
		return FileWriteResult{Status: "conflict", Version: &FileVersion{Status: "missing", Cwd: root, Path: p.display}}
	}
	if err != nil {
		return saveError(err)
	}
	if err := writable.Close(); err != nil {
		return saveError(err)
	}

	temp := filepath.Join(filepath.Dir(p.target), ".byspace-"+rand.Text()+".tmp")
	f, err := p.root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return saveError(err)
	}
	defer func() {
		if temp != "" {
			_ = p.root.Remove(temp)
		}
	}()
	if err := ops.stage(f, content, original.Mode().Perm()); err != nil {
		return saveError(err)
	}
	staged, err := p.root.Stat(temp)
	if err != nil {
		return saveError(err)
	}

	lock.Lock()
	defer lock.Unlock()
	current, err := resolveWorkspaceEntry(p.root, filepath.FromSlash(p.display))
	if err != nil {
		return saveError(err)
	}
	latest, info := current.version(root, forEdit)
	if latest.Status == "error" {
		return FileWriteResult{Status: "error", Error: latest.Error}
	}
	sameTarget := current.target == p.target && os.SameFile(original, info)
	unchanged := latest.Revision == v.Revision && sameTarget && original.Mode() == info.Mode()
	if !unchanged {
		return FileWriteResult{Status: "conflict", Version: &latest}
	}
	if err := ops.rename(p.root, temp, p.target); err != nil {
		return saveError(err)
	}
	temp = ""
	return savedFile(staged, content)
}

func (ops saveOps) stage(f *os.File, content string, mode os.FileMode) error {
	n, err := ops.write(f, content)
	if err == nil && n != len(content) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
