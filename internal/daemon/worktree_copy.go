// Git pattern semantics follow plugins/worktree-include (Carlos Precioso,
// MIT, see plugins/worktree-include/LICENSE). Only explicitly granted local
// paths are candidates. A repository cannot enlarge this set.
package daemon

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ByteTrue/byspace/internal/config"
)

var privateFile = regexp.MustCompile(`(?i)(^|/)(\.git|\.env|\.ssh|\.aws|\.gnupg|\.npmrc|\.netrc|\.docker|id_rsa|id_ed25519|.*(secret|token|password|credential)|.*\.(pem|key|pfx|p12))($|[./_-])`)

func copyIncluded(home, source, target string) error {
	doc, err := config.Read(home)
	if err != nil {
		return err
	}
	grants, _ := doc.Get("worktrees.copyFiles")
	bySource, _ := grants.(map[string]any)
	files, _ := bySource[source].([]any)
	if len(files) == 0 {
		return nil
	}
	src, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer dst.Close()
	const rules = ".worktreeinclude"
	st, err := src.Lstat(rules)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return errors.New("invalid include rules")
	}
	data, err := src.ReadFile(rules)
	if err != nil {
		return err
	}
	// Use Git itself to parse escapes, negations, anchored globs and comments,
	// separate from the two real checkouts' standard ignore rules.
	scratch, err := os.MkdirTemp(home, ".include-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	if _, err = localGit(scratch, "", "init", "-q", "--template="); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(scratch, ".gitignore"), data, 0600); err != nil {
		return err
	}
	for _, v := range files {
		name, _ := v.(string)
		if !filepath.IsLocal(name) || strings.ContainsAny(name, "\\:\x00") || filepath.ToSlash(filepath.Clean(name)) != name || privateFile.MatchString(name) {
			continue
		}
		ok, err := ignored(scratch, name)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err = copyGrantedFile(src, dst, name, string(data), scratch); err != nil {
			return err
		}
	}
	return nil
}

func ignored(root, name string) (bool, error) {
	out, err := localGit(root, "./"+name+"\x00", "check-ignore", "--stdin", "-z")
	var e *exec.ExitError
	if errors.As(err, &e) && e.ExitCode() == 1 {
		return false, nil
	}
	return out != "", err
}

func copyGrantedFile(src, dst *os.Root, name, patterns, scratch string) error {
	parts := strings.Split(name, "/")
	insideIgnored := false
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		st, err := src.Lstat(prefix)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if i == len(parts)-1 {
			if !st.Mode().IsRegular() {
				return nil
			}
			break
		}
		if !st.IsDir() {
			return nil
		}
		if _, e := src.Lstat(prefix + "/.git"); !errors.Is(e, os.ErrNotExist) {
			return nil
		}
		if insideIgnored {
			continue
		}
		// A bare filename pattern does not descend into an ignored directory.
		hidden, err := ignored(src.Name(), prefix+"/")
		if err != nil {
			return err
		}
		if hidden {
			explicit, err := ignored(scratch, prefix+"/")
			if err != nil {
				return err
			}
			if !explicit && !namesInside(patterns, prefix+"/") {
				return nil
			}
			insideIgnored = true
		}
	}
	ok, err := ignored(src.Name(), name)
	if err != nil || !ok {
		return err
	}
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		st, e := dst.Lstat(prefix)
		if errors.Is(e, os.ErrNotExist) {
			break
		}
		if e != nil {
			return e
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return errors.New("unsafe destination")
		}
		if i == len(parts)-1 {
			return nil
		}
		if !st.IsDir() {
			return errors.New("invalid directory")
		}
	}
	ok, err = ignored(dst.Name(), name)
	if err != nil || !ok {
		return err
	}
	if err = dst.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	out, err := dst.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	in, err := src.Open(name)
	if err == nil {
		_, err = io.Copy(out, in)
		in.Close()
	}
	closeErr := out.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func namesInside(patterns, dir string) bool {
	for line := range strings.SplitSeq(strings.TrimPrefix(patterns, "\ufeff"), "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "/")
		if strings.HasPrefix(line, "!") || strings.HasPrefix(line, "#") || !strings.Contains(strings.TrimSuffix(line, "/"), "/") {
			continue
		}
		literal := line
		if i := strings.IndexAny(line, "*?[\\"); i >= 0 {
			literal = line[:i]
		}
		if strings.HasPrefix(literal, dir) || strings.HasPrefix(dir, literal) {
			return true
		}
	}
	return false
}
