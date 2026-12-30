package desktop

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ByteTrue/byspace/internal/local"
)

var attachmentName = regexp.MustCompile(`^([A-Za-z0-9_-]+)(?:\.[A-Za-z0-9]{1,16})?$`)

// All mutations including window registration are serialized by host.mu.
// A nil report keeps the store intact until that window has loaded.
func (w *Window) attachment(command string, args json.RawMessage) (any, error) {
	var r struct {
		Path, SourcePath, AttachmentID, Extension, Base64 string
		Bytes                                             []byte
		ReferencedIDs                                     []string
	}
	if err := json.Unmarshal(args, &r); err != nil {
		return nil, err
	}
	dir := filepath.Join(w.host.home, "desktop-attachments")
	if err := local.Prepare(dir); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if command == "garbage_collect_attachment_files" {
		if r.ReferencedIDs == nil {
			return nil, errors.New("Missing attachment references")
		}
		w.refs = map[string]bool{}
		for _, id := range r.ReferencedIDs {
			w.refs[id] = true
		}
		live := map[string]bool{}
		for window := range w.host.windows {
			if window.refs == nil {
				return 0, nil
			}
			for id := range window.refs {
				live[id] = true
			}
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		count := 0
		for _, entry := range files {
			m := attachmentName.FindStringSubmatch(entry.Name())
			if m != nil && entry.Type().IsRegular() && !live[m[1]] {
				if err := root.Remove(entry.Name()); err != nil {
					return nil, err
				}
				count++
			}
		}
		return count, nil
	}
	name := r.AttachmentID
	if r.Extension != "" {
		name += "." + strings.TrimPrefix(r.Extension, ".")
	}
	if r.Path != "" {
		if filepath.Dir(r.Path) != dir {
			return nil, errors.New("Outside desktop attachment storage")
		}
		name = filepath.Base(r.Path)
	}
	match := attachmentName.FindStringSubmatch(name)
	if match == nil || !filepath.IsLocal(name) {
		return nil, errors.New("Invalid attachment name")
	}
	info, err := root.Lstat(name)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if info != nil && !info.Mode().IsRegular() {
		return nil, errors.New("Invalid attachment file")
	}
	switch command {
	case "find_attachment_file":
		if info == nil {
			return nil, nil
		}
		return fields{"path": filepath.Join(dir, name), "byteSize": info.Size()}, nil
	case "delete_attachment_file":
		delete(w.refs, match[1])
		if info != nil {
			if err := root.Remove(name); err != nil {
				return nil, err
			}
		}
		return true, nil
	case "read_file_base64":
		b, err := root.ReadFile(name)
		if err != nil {
			return nil, err
		}
		return base64.StdEncoding.EncodeToString(b), nil
	case "write_attachment_base64":
		r.Bytes, err = base64.StdEncoding.DecodeString(r.Base64)
		if err != nil {
			return nil, err
		}
	case "copy_attachment_file":
		if w.ConfirmFile == nil || !w.ConfirmFile(r.SourcePath) {
			return nil, errors.New("Select a local attachment first")
		}
		r.Bytes, err = os.ReadFile(r.SourcePath)
		if err != nil {
			return nil, err
		}
	}
	if err := root.WriteFile(name, r.Bytes, 0600); err != nil {
		return nil, err
	}
	if w.refs != nil {
		w.refs[match[1]] = true
	}
	return fields{"path": filepath.Join(dir, name), "byteSize": len(r.Bytes)}, nil
}
