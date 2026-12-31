package daemon

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

func (a *access) mutateEntry(p *peer, r fileRequest) {
	out := result{"requestId": r.RequestID, "cwd": r.Cwd, "path": r.Path, "success": false, "error": nil}
	field := ""
	switch r.Type {
	case "fs.entry.create.request":
		out["parentPath"] = r.ParentPath
		field = "path"
	case "fs.entry.rename.request":
		field = "renamedPath"
	case "fs.entry.duplicate.request":
		field = "duplicatedPath"
	}
	if field != "" {
		out[field] = nil
	}
	defer p.emit(strings.TrimSuffix(r.Type, "request")+"response", out)
	root, e := a.fileRoot(r.Cwd)
	if e == nil {
		defer root.Close()
		var next string
		next, e = changeEntry(root, r)
		if e == nil {
			out["success"] = true
			if field != "" {
				out[field] = next
			}
			return
		}
	}
	switch {
	case errors.Is(e, os.ErrExist):
		out["error"] = "A file or folder with that name already exists"
		if r.Type == "fs.entry.create.request" || r.Type == "fs.entry.rename.request" {
			out["error"] = fmt.Sprintf("%q already exists", strings.TrimSpace(r.Name))
		}
	case errors.Is(e, os.ErrNotExist):
		out["error"] = "File or folder no longer exists"
	default:
		out["error"] = e.Error()
	}
}

func changeEntry(root *os.Root, r fileRequest) (string, error) {
	name := strings.TrimSpace(r.Name)
	if r.Type == "fs.entry.create.request" || r.Type == "fs.entry.rename.request" {
		if !validName(name) || privateFile.MatchString(name) {
			return "", errors.New("Invalid name")
		}
	}
	if r.Type == "fs.entry.create.request" {
		if st, e := safeEntry(root, r.ParentPath); e != nil || !st.IsDir() {
			return "", errors.New("Parent path is not a directory")
		}
		dest := path.Join(r.ParentPath, name)
		switch r.Kind {
		case "directory":
			return dest, root.Mkdir(dest, 0755)
		case "file":
			f, e := root.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
			if e != nil {
				return "", e
			}
			return dest, f.Close()
		default:
			return "", errors.New("Invalid entry kind")
		}
	}
	if r.Path == "." {
		return "", errors.New("Cannot change the workspace root")
	}
	st, e := safeEntry(root, r.Path)
	if e != nil {
		return "", e
	}
	switch r.Type {
	case "fs.entry.delete.request":
		return "", root.RemoveAll(r.Path)
	case "fs.entry.rename.request":
		dest := path.Join(path.Dir(r.Path), name)
		if dest == r.Path {
			return dest, nil
		}
		if _, e := root.Lstat(dest); !errors.Is(e, os.ErrNotExist) {
			return "", os.ErrExist
		}
		if repo, e := repository(r.Cwd); e == nil && insideDir(repo, r.Cwd) {
			tracked, e := localGit(r.Cwd, "", "ls-files", "-z", "--", ":(literal)"+r.Path)
			if e != nil {
				return "", errors.New("Unable to check tracked path")
			}
			if tracked != "" {
				if _, e := localGit(r.Cwd, "", "mv", "--", r.Path, dest); e != nil {
					return "", errors.New("Unable to rename tracked path")
				}
				return dest, nil
			}
		}
		return dest, root.Rename(r.Path, dest)
	default:
		ext := path.Ext(r.Path)
		if st.IsDir() || ext == path.Base(r.Path) {
			ext = ""
		}
		for i := 1; i <= 10000; i++ {
			suffix := " copy"
			if i > 1 {
				suffix += fmt.Sprint(" ", i)
			}
			dest := strings.TrimSuffix(r.Path, ext) + suffix + ext
			if _, e := root.Lstat(dest); e == nil {
				continue
			} else if !errors.Is(e, os.ErrNotExist) {
				return "", e
			}
			return dest, duplicateEntry(root, r.Path, dest)
		}
		return "", os.ErrExist
	}
}
func duplicateEntry(root *os.Root, src, dest string) error {
	created := false
	err := fs.WalkDir(root.FS(), src, func(name string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		st, e := safeEntry(root, name)
		if e != nil {
			return e
		}
		target := dest + strings.TrimPrefix(name, src)
		if st.IsDir() {
			e = root.Mkdir(target, st.Mode().Perm())
			if e == nil {
				created = true
			}
			return e
		}
		in, e := openRegular(root, name)
		if e != nil {
			return e
		}
		defer in.Close()
		out, e := root.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, st.Mode().Perm())
		if e != nil {
			return e
		}
		created = true
		_, e = io.Copy(out, in)
		if closeErr := out.Close(); e == nil {
			e = closeErr
		}
		return e
	})
	if err != nil && created {
		root.RemoveAll(dest)
	}
	return err
}

func (a *access) searchEntries(r directoryRequest) result {
	dirs := []string{}
	entries := []result{}
	out := result{"directories": dirs, "entries": entries, "error": nil}
	root, e := a.fileRoot(r.Cwd)
	if e != nil {
		out["error"] = e.Error()
		return out
	}
	defer root.Close()
	if r.Limit < 1 || r.Limit > 100 {
		r.Limit = 50
	}
	query := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(r.Query), "\\", "/"))
	match := func(name string) bool {
		rest := strings.ToLower(name)
		if r.MatchMode == "suffix" {
			return strings.HasSuffix(rest, query)
		}
		for _, ch := range query {
			_, tail, ok := strings.Cut(rest, string(ch))
			if !ok {
				return false
			}
			rest = tail
		}
		return true
	}
	var candidates []result
	fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return nil
		}
		if d.IsDir() && (d.Name() == "node_modules" || privateFile.MatchString(name) || query == "") {
			if query != "" || privateFile.MatchString(name) {
				return fs.SkipDir
			}
		}
		kind := "file"
		if d.IsDir() {
			kind = "directory"
		}
		want := d.IsDir() && (r.IncludeDirectories == nil || *r.IncludeDirectories) || !d.IsDir() && r.IncludeFiles
		if want && match(name) {
			if _, e := safeEntry(root, name); e == nil {
				candidates = append(candidates, result{"kind": kind, "path": name})
			}
		}
		if len(candidates) >= r.Limit*4 {
			return fs.SkipAll
		}
		if query == "" && d.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
	ignoredPaths := map[string]bool{}
	if len(candidates) > 0 {
		var input strings.Builder
		for _, v := range candidates {
			input.WriteString(str(v["path"]) + "\x00")
		}
		if b, e := localGit(r.Cwd, input.String(), "check-ignore", "--stdin", "-z"); e == nil {
			for _, s := range strings.Split(b, "\x00") {
				ignoredPaths[s] = true
			}
		}
	}
	for _, v := range candidates {
		s := str(v["path"])
		if ignoredPaths[s] {
			continue
		}
		if v["kind"] == "directory" {
			dirs = append(dirs, s)
		}
		entries = append(entries, v)
		if len(entries) == r.Limit {
			break
		}
	}
	out["entries"], out["directories"] = entries, dirs
	return out
}
