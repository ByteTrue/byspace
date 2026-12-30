package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

var codexSharedNames = []string{"AGENTS.md", "skills", "rules"}

// A matching target alone cannot distinguish a replacement or a pre-existing
// user link. Only record the identity of links created during this opt-in.
func linkID(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return "", errInstance
	}
	id, err := codexLinkIdentity(path, info)
	if err != nil || id == "" {
		return "", errInstance
	}
	return id, nil
}

func (s *ConfigStore) shareCodexFiles(dir string, r codexRecord) (err error) {
	source := os.Getenv("CODEX_HOME")
	if source == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		source = filepath.Join(user, ".codex")
	}
	if !filepath.IsAbs(source) || !plainDirectory(source) {
		if _, err := os.Lstat(source); os.IsNotExist(err) && len(r.Links) == 0 {
			return nil
		}
		return errInstance
	}
	if r.Links == nil {
		r.Links = make(map[string]string)
	}
	var created []string
	defer func() {
		if err != nil {
			for _, name := range created {
				path := filepath.Join(dir, "codex", name)
				if id, e := linkID(path); e == nil && id == r.Links[name] {
					_ = os.Remove(path)
				}
			}
		}
	}()
	for _, name := range codexSharedNames {
		from, to := filepath.Join(source, name), filepath.Join(dir, "codex", name)
		info, e := os.Lstat(from)
		if os.IsNotExist(e) && r.Links[name] == "" {
			continue
		}
		if e != nil || info.Mode()&os.ModeSymlink != 0 || from == to {
			return errInstance
		}
		if owned := r.Links[name]; owned != "" {
			target, e := os.Readlink(to)
			id, check := linkID(to)
			if e != nil || check != nil || id != owned || target != from {
				return errInstance
			}
			continue
		}
		if err := os.Symlink(from, to); err != nil {
			return err
		}
		id, e := linkID(to)
		if e != nil {
			return e
		}
		r.Links[name] = id
		created = append(created, name)
	}
	if len(created) == 0 {
		return nil
	}
	data, err := json.Marshal(r)
	if err != nil || len(data) > 131072 {
		return errInstance
	}
	return s.writeAtomic(filepath.Join(dir, ".codex-setup"), data, 0600)
}

// Stage verified links outside the CLI home while holding the instance lock.
// A failed settings commit restores the same filesystem objects.
func disableCodexSharing(dir string, owned map[string]string, commit func() error) (err error) {
	home := filepath.Join(dir, "codex")
	if _, e := os.Lstat(home); os.IsNotExist(e) && len(owned) == 0 {
		return commit()
	}
	if !plainDirectory(home) {
		return errInstance
	}
	var names []string
	for _, name := range codexSharedNames {
		path := filepath.Join(home, name)
		info, e := os.Lstat(path)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return errInstance
		}
		if owned[name] == "" && info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		if id, e := linkID(path); e != nil || id != owned[name] {
			return errInstance
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return commit()
	}
	stage, err := os.MkdirTemp(dir, ".unshare-")
	if err != nil {
		return err
	}
	var moved []string
	defer func() {
		for _, name := range moved {
			backup, path := filepath.Join(stage, name), filepath.Join(home, name)
			if err != nil {
				if _, e := os.Lstat(path); os.IsNotExist(e) {
					err = errors.Join(err, os.Rename(backup, path))
				}
			} else if id, e := linkID(backup); e == nil && id == owned[name] {
				_ = os.Remove(backup)
			}
		}
		_ = os.Remove(stage)
	}()
	for _, name := range names {
		backup := filepath.Join(stage, name)
		if err := os.Rename(filepath.Join(home, name), backup); err != nil {
			return err
		}
		moved = append(moved, name)
		if id, e := linkID(backup); e != nil || id != owned[name] {
			return errInstance
		}
	}
	return commit()
}
