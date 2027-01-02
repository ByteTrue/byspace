package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/ByteTrue/byspace/internal/local"
)

var profileLinks sync.Mutex

func prepareProviderHome(id string, cfg result, home string) error {
	if err := prepareToolHome(home); err != nil {
		return err
	}
	settings := object(cfg["instanceSettings"])
	var target, source string
	var entries []string
	switch {
	case id == "codex" && object(settings["codexHome"])["mode"] == "managed":
		target, source = home, effectiveCodexHome("")
		entries = []string{"AGENTS.md", "skills", "rules"}
	case id == "claude" && object(settings["configDir"])["mode"] == "managed":
		target, source = filepath.Join(home, ".claude"), os.Getenv("CLAUDE_CONFIG_DIR")
		if source == "" {
			root, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			source = filepath.Join(root, ".claude")
		}
		entries = []string{"CLAUDE.md", "skills", "commands", "agents", "rules"}
	default:
		return nil
	}
	profileLinks.Lock()
	defer profileLinks.Unlock()
	if err := local.Prepare(target); err != nil {
		return err
	}
	if fi, err := os.Lstat(target); err != nil || !fi.IsDir() {
		return errors.New("Invalid managed profile directory")
	}
	if id == "codex" {
		if err := keepManagedCodexLogin(target); err != nil {
			return fmt.Errorf("prepare managed Codex config: %w", err)
		}
	}
	enabled := settings["shareStaticConfig"] == true
	if enabled && !validProfilePath(source) {
		return errors.New("Sharing requires an absolute local CLI directory")
	}
	for _, name := range entries {
		if err := syncStaticEntry(filepath.Join(source, name), filepath.Join(target, name), enabled); err != nil {
			if errors.Is(err, os.ErrPermission) {
				return fmt.Errorf("Cannot link %s. Allow symbolic links or turn off sharing. On Windows, check Developer Mode", name)
			}
			return fmt.Errorf("Cannot update shared %s in managed profile", name)
		}
	}
	return nil
}

var loginStoreSetting = regexp.MustCompile("(?m)^[ \\t]*[\"']?cli_auth_credentials_store[\"']?[ \\t]*=")

// Keep managed logins scoped to this directory. Codex requires root keys
// before the first table. Preserve explicit settings and never follow links.
func keepManagedCodexLogin(dir string) error {
	path := filepath.Join(dir, "config.toml")
	var config string
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("expected a regular config.toml")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		config = strings.TrimPrefix(string(data), "\ufeff")
		if loginStoreSetting.MatchString(config) {
			return nil
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString("cli_auth_credentials_store = \"file\"\n" + config)
	if closeErr := tmp.Close(); err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	return os.Rename(tmp.Name(), path)
}

// Only retire links we created. Never replace an existing destination, even
// when it is a broken link or a user has replaced a previously shared file.
func syncStaticEntry(source, dest string, enabled bool) error {
	const signature = "BySpace shared entry v1\n"
	marker := filepath.Join(filepath.Dir(dest), ".byspace-linked-"+filepath.Base(dest))
	info, err := os.Lstat(marker)
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() > 128<<10 {
			return errors.New("invalid link record")
		}
		recorded, err := os.ReadFile(marker)
		if err != nil {
			return err
		}
		previous, ours := strings.CutPrefix(string(recorded), signature)
		if !ours || !filepath.IsAbs(previous) {
			return errors.New("unexpected link record")
		}
		if current, err := os.Readlink(dest); err == nil && current == previous {
			if enabled && current == source {
				return nil
			}
			if err := os.Remove(dest); err != nil {
				return err
			}
		}
		if err := os.Remove(marker); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if !enabled {
		return nil
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		return err
	}
	fi, err := os.Lstat(source)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() && !fi.Mode().IsRegular() && fi.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	if err := linkProfileEntry(source, dest, fi.IsDir()); err != nil {
		return err
	}
	f, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		_, err = f.WriteString(signature + source)
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		if current, e := os.Readlink(dest); e == nil && current == source {
			_ = os.Remove(dest)
		}
	}
	return err
}
