package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSwitchBranchRefusals(t *testing.T) {
	for _, tc := range []string{"staged", "unstaged", "untracked", "pending", "corrupt index", "tag", "file", "ambiguous", "vanished", "@", "@{-1}", "--detach", "topic..name"} {
		t.Run(tc, func(t *testing.T) {
			root := t.TempDir()
			git := func(args ...string) string { return gitOutput(t, root, args...) }
			write := func(path, value string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(root, path), []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			}
			git("init", "-q", "-b", "main")
			git("config", "user.name", "Fixture")
			git("config", "user.email", "test@example.org")
			write("file", "original")
			git("add", "file")
			git("commit", "-m", "initial")
			git("switch", "-c", "target")
			git("switch", "main")
			sibling := filepath.Join(t.TempDir(), "sibling")
			git("worktree", "add", "-b", "occupied", sibling)
			branch := "target"
			switch tc {
			case "staged", "unstaged":
				write("file", "new")
				if tc == "staged" {
					git("add", "file")
				}
			case "untracked":
				git("config", "status.showUntrackedFiles", "no")
				write("new", "keep")
			case "pending":
				write(".git/MERGE_HEAD", git("rev-parse", "HEAD"))
			case "corrupt index":
				write(".git/index", "broken")
			case "tag":
				git("tag", tc)
				branch = tc
			case "ambiguous":
				for _, remote := range []string{"origin", "other"} {
					git("remote", "add", remote, t.TempDir())
					git("update-ref", "refs/remotes/"+remote+"/"+tc, "HEAD")
				}
				git("config", "checkout.defaultRemote", "origin")
				branch = tc
			default:
				branch = tc
			}
			snapshot := func() string {
				var state strings.Builder
				for _, path := range []string{"file", "new", ".git/index", ".git/HEAD", ".git/MERGE_HEAD", filepath.Join(sibling, "file")} {
					if !filepath.IsAbs(path) {
						path = filepath.Join(root, path)
					}
					data, err := os.ReadFile(path)
					if err != nil && !os.IsNotExist(err) {
						t.Fatal(err)
					}
					state.Write(data)
				}
				state.WriteString(git("worktree", "list", "--porcelain"))
				state.WriteString(git("show-ref"))
				return state.String()
			}
			before := snapshot()
			err := SwitchBranch(t.Context(), root, branch, false, "", nil)
			if err == nil || snapshot() != before {
				t.Fatalf("expected unchanged checkout on refusal, got %v", err)
			}
		})
	}
}

func TestSwitchRemoteBranchAndLiteralLocal(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string { return strings.TrimSuffix(gitOutput(t, root, args...), "\n") }
	git("init", "-q", "-b", "main")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "test@example.org")
	git("commit", "--allow-empty", "-m", "initial")
	git("remote", "add", "fork", t.TempDir())
	const name = "发布/#123"
	const remote = "refs/remotes/fork/" + name
	git("update-ref", remote, "HEAD")
	want := git("rev-parse", "HEAD")
	git("commit", "--allow-empty", "-m", "different")
	const local = "origin/发布\u00a0"
	git("branch", local)
	git("tag", name)
	for _, branch := range []string{name, local} {
		if err := SwitchBranch(t.Context(), root, branch, false, "", nil); err != nil {
			t.Fatal(err)
		}
		if got := git("symbolic-ref", "HEAD"); got != "refs/heads/"+branch {
			t.Fatal(got)
		}
		if branch == name {
			if got := git("rev-parse", "HEAD"); got != want {
				t.Fatal(got)
			}
			if got := git("for-each-ref", "--format=%(upstream)", "refs/heads/"+name); got != remote {
				t.Fatal(got)
			}
		}
	}
	for _, entry := range ListBranchSuggestions(t.Context(), root, "", 50) {
		if entry.Name == local && entry.HasLocal {
			return
		}
	}
	t.Fatal("literal local name missing")
}

func TestResolveBranchRefUsesOnlyTheSelectedNamespace(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) string { return strings.TrimSpace(gitOutput(t, repo, args...)) }
	git("init", "-q", "-b", "main")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "test@example.org")
	git("remote", "add", "origin", t.TempDir())
	git("remote", "add", "fork", t.TempDir())
	tips := map[string]string{}
	for _, ref := range []string{"refs/heads/release", "refs/remotes/origin/release", "refs/remotes/fork/release", "refs/tags/release"} {
		git("commit", "--allow-empty", "-m", ref)
		git("update-ref", ref, "HEAD")
		if !strings.HasPrefix(ref, "refs/tags/") {
			tips[ref] = git("rev-parse", "HEAD")
		}
	}
	for ref, want := range tips {
		got, err := ResolveBranchRef(t.Context(), repo, ref)
		if err != nil || got.Name != "release" || got.Ref != ref || got.SHA != want {
			t.Fatalf("resolve %s: %+v, %v", ref, got, err)
		}
	}
	git("symbolic-ref", "refs/remotes/fork/alias", "refs/heads/release")
	for _, ref := range []string{"refs/tags/release", "refs/remotes/fork/alias", "refs/remotes/other/release", "refs/heads/release~", "@{-1}", "--help", "@"} {
		if _, err := ResolveBranchRef(t.Context(), repo, ref); err == nil {
			t.Fatalf("accepted %q", ref)
		}
	}
}
