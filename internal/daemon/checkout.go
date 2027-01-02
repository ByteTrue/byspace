package daemon

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var repositoryName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*/[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// Cloning is an explicit operation. Use only a fixed public forge, without
// redirects, interactive prompts, ambient Git settings, helpers or hooks.
func (a *access) cloneProject(p *peer, r directoryRequest) (result, error) {
	repo := strings.TrimSpace(r.Repo)
	url := strings.HasPrefix(repo, "https://github.com/")
	repo = strings.TrimSuffix(strings.TrimPrefix(repo, "https://github.com/"), ".git")
	out := result{"repo": r.Repo, "checkoutPath": nil, "project": nil, "error": nil}
	if !repositoryName.MatchString(repo) || (!url && r.CloneProtocol != "https") || r.CloneProtocol == "ssh" || strings.TrimSpace(r.TargetDirectory) == "" {
		out["error"] = "Select a public GitHub repository over HTTPS"
		return out, nil
	}
	parent := expand(r.TargetDirectory)
	path := filepath.Join(parent, filepath.Base(repo))
	if !filepath.IsLocal(filepath.Base(repo)) || filepath.Dir(path) != parent {
		out["error"] = "Invalid checkout path"
		return out, nil
	}
	out["repo"], out["checkoutPath"] = repo, path
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		out["error"] = "Checkout path already exists"
		return out, nil
	}
	if err := os.MkdirAll(parent, 0755); err != nil {
		out["error"] = err.Error()
		return out, nil
	}
	stage, err := os.MkdirTemp(parent, ".byspace-clone-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	checkout := filepath.Join(stage, "checkout")
	cmd := exec.CommandContext(ctx, "git", "-c", "credential.helper=", "-c", "http.followRedirects=false", "-c", "core.hooksPath="+os.DevNull, "clone", "--template=", "--", "https://github.com/"+repo+".git", checkout)
	configureGitProcess(cmd)
	cmd.Dir = stage
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + stage, "USERPROFILE=" + stage, "SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=https"}
	a.mu.Unlock()
	err = cmd.Run()
	a.mu.Lock()
	if !a.peers[p] || !a.caller(p).can("workspace.manage") {
		return nil, denied
	}
	if err != nil {
		out["error"] = "Git clone failed: " + err.Error()
		return out, nil
	}
	if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		out["error"] = "Checkout path already exists"
		return out, nil
	}
	if err = os.Rename(checkout, path); err != nil {
		out["error"] = err.Error()
		return out, nil
	}
	registered, err := a.directory(p, directoryRequest{Type: "project.add.request", Cwd: path})
	if err != nil {
		return nil, err
	}
	out["project"], out["error"] = registered["project"], registered["error"]
	return out, nil
}

// Read only the checkout's own origin. Do not evaluate includes, helpers,
// credential stores or remote commands to compute equivalence metadata.
var originName = regexp.MustCompile(`^(?:https?://|ssh://git@|git@)([A-Za-z0-9.-]+)(?::([0-9]+))?[:/]([A-Za-z0-9._/-]+)$`)

func identifyCheckout(p result, path string) {
	for root := path; ; root = filepath.Dir(root) {
		git := filepath.Join(root, ".git")
		if st, err := os.Lstat(git); err == nil && (st.IsDir() || st.Mode().IsRegular()) {
			// A parent marker identifies the project even on hosts that cannot
			// offer Git worktrees. Keep the project key independent of PATH.
			if _, err := exec.LookPath("git"); err == nil {
				p["projectKind"] = "git"
			}
			if !st.IsDir() {
				return
			}
			config := filepath.Join(git, "config")
			info, err := os.Lstat(config)
			if err != nil || !info.Mode().IsRegular() {
				return
			}
			f, err := os.Open(config)
			if err != nil {
				return
			}
			defer f.Close()
			scan := bufio.NewScanner(io.LimitReader(f, 1<<20))
			origin := false
			for scan.Scan() {
				line := strings.TrimSpace(scan.Text())
				if strings.HasPrefix(line, "[") {
					origin = strings.EqualFold(line, `[remote "origin"]`)
					continue
				}
				key, value, ok := strings.Cut(line, "=")
				if !origin || !ok || !strings.EqualFold(strings.TrimSpace(key), "url") {
					continue
				}
				parts := originName.FindStringSubmatch(strings.TrimSpace(value))
				if parts == nil {
					return
				}
				host := strings.ToLower(parts[1])
				repo := strings.TrimSuffix(strings.TrimSuffix(parts[3], "/"), ".git")
				if host == "github.com" {
					repo = strings.ToLower(repo)
				}
				if parts[2] != "" {
					host += ":" + parts[2]
				}
				equiv := "remote:" + host + "/" + repo
				if root != path {
					rel, _ := filepath.Rel(root, path)
					equiv += "#subdir:" + filepath.ToSlash(rel)
				}
				p["projectKey"] = equiv
				return
			}
			return
		}
		if filepath.Dir(root) == root {
			return
		}
	}
}
