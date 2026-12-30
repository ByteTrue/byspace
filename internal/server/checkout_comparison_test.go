package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/testutil"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestCheckoutComparisonMissingBaseRespondsWithError(t *testing.T) {
	testutil.IsolateFileGit(t)
	repo := t.TempDir()
	gitInit(t, repo)
	writeRepoFile(t, repo, "file.txt", "base\n")
	gitIn(t, repo, "add", "file.txt")
	gitIn(t, repo, "commit", "-qm", "base")
	writeRepoFile(t, repo, "file.txt", "working\n")

	srv := newFactoryTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	req := diffSubscribeMessage("comparison", "missing", repo)
	req["compare"] = map[string]any{"mode": "base", "baseRef": "refs/heads/missing"}
	sendSessionFrame(t, ctx, ws, req)
	got := readSessionPayloadUntil(t, ctx, ws, "checkout.diff.subscribe.response", nil)
	if got["error"] == nil || len(got["files"].([]any)) != 0 {
		t.Fatalf("missing base must return an error and no files, got %v", got)
	}
}

func TestCheckoutComparisonAllReportsNetChangesAcrossWorktrees(t *testing.T) {
	testutil.IsolateFileGit(t)
	repo := t.TempDir()
	gitInit(t, repo)
	topic := filepath.Join(t.TempDir(), "topic")
	sibling := filepath.Join(t.TempDir(), "sibling")
	baseFile := "base\nkeep 1\nkeep 2\nkeep 3\nkeep 4\nkeep 5\n"
	writeRepoFile(t, repo, "old name.txt", baseFile)
	writeRepoFile(t, repo, "recreated.txt", "exactly restored\n")
	writeRepoFile(t, repo, "spacing.txt", "a b\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-qm", "base")
	gitIn(t, repo, "branch", "comparison-base")
	gitIn(t, repo, "worktree", "add", "-qb", "topic", topic)
	gitIn(t, repo, "worktree", "add", "-qb", "sibling", sibling)
	writeRepoFile(t, repo, "base-only.txt", "not on either feature branch\n")
	gitIn(t, repo, "add", "base-only.txt")
	gitIn(t, repo, "commit", "-qm", "base diverges")
	gitIn(t, repo, "branch", "-f", "comparison-base", "HEAD")
	gitIn(t, topic, "mv", "old name.txt", "new name.txt")
	gitIn(t, topic, "rm", "recreated.txt")
	writeRepoFile(t, topic, "new name.txt", strings.Replace(baseFile, "base", "committed", 1))
	gitIn(t, topic, "add", ".")
	gitIn(t, topic, "commit", "-qm", "rename and edit")
	writeRepoFile(t, topic, "new name.txt", strings.Replace(baseFile, "base", "staged", 1))
	gitIn(t, topic, "add", "new name.txt")
	working := strings.Replace(baseFile, "base", "working", 1)
	writeRepoFile(t, topic, "new name.txt", working)
	writeRepoFile(t, topic, "recreated.txt", "exactly restored\n")
	writeRepoFile(t, topic, "spacing.txt", "a  b\n")
	writeRepoFile(t, sibling, "sibling.txt", "sibling only\n")

	indexPath := func(cwd string) string {
		return runGitOut(t, cwd, "rev-parse", "--path-format=absolute", "--git-path", "index")
	}
	read := func(file string) string {
		t.Helper()
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	topicIndex, siblingIndex := read(indexPath(topic)), read(indexPath(sibling))
	topicHead := runGitOut(t, topic, "rev-parse", "HEAD")
	siblingHead := runGitOut(t, sibling, "rev-parse", "HEAD")

	srv := newFactoryTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	compare := func(id, cwd, mode string, whitespace bool) []workspace.ParsedDiffFile {
		t.Helper()
		req := diffSubscribeMessage(id, id, cwd)
		req["compare"] = map[string]any{"mode": mode, "baseRef": "refs/heads/comparison-base", "ignoreWhitespace": whitespace}
		sendSessionFrame(t, ctx, ws, req)
		got := readSessionPayloadUntil(t, ctx, ws, "checkout.diff.subscribe.response", nil)
		if got["error"] != nil {
			t.Fatalf("compare %s: %v", id, got["error"])
		}
		raw, err := json.Marshal(got["files"])
		if err != nil {
			t.Fatal(err)
		}
		var files []workspace.ParsedDiffFile
		if err := json.Unmarshal(raw, &files); err != nil {
			t.Fatal(err)
		}
		return files
	}
	assertChange := func(files []workspace.ParsedDiffFile, count int, oldPath, removed, added string) {
		t.Helper()
		if len(files) != count || files[0].Path != "new name.txt" || files[0].OldPath != oldPath {
			t.Fatalf("expected %d files including the change at new name.txt from %q, got %+v", count, oldPath, files)
		}
		var changes []string
		for _, hunk := range files[0].Hunks {
			for _, line := range hunk.Lines {
				if line.Type == "add" || line.Type == "remove" {
					changes = append(changes, line.Type+":"+line.Content)
				}
			}
		}
		if !slices.Equal(changes, []string{"remove:" + removed, "add:" + added}) {
			t.Fatalf("net lines = %q", changes)
		}
	}
	assertChange(compare("all", topic, "all", false), 2, "old name.txt", "base", "working")
	assertChange(compare("filtered", topic, "all", true), 1, "old name.txt", "base", "working")
	assertChange(compare("committed", topic, "base", false), 2, "old name.txt", "base", "committed")
	assertChange(compare("uncommitted", topic, "uncommitted", false), 3, "", "committed", "working")
	if files := compare("sibling", sibling, "all", false); len(files) != 1 || files[0].Path != "sibling.txt" {
		t.Fatalf("sibling comparison = %+v", files)
	}
	if read(indexPath(topic)) != topicIndex || read(indexPath(sibling)) != siblingIndex ||
		runGitOut(t, topic, "rev-parse", "HEAD") != topicHead || runGitOut(t, sibling, "rev-parse", "HEAD") != siblingHead ||
		runGitOut(t, topic, "symbolic-ref", "HEAD") != "refs/heads/topic" ||
		runGitOut(t, sibling, "symbolic-ref", "HEAD") != "refs/heads/sibling" ||
		read(filepath.Join(topic, "new name.txt")) != working ||
		read(filepath.Join(topic, "recreated.txt")) != "exactly restored\n" ||
		read(filepath.Join(sibling, "sibling.txt")) != "sibling only\n" {
		t.Fatal("comparison changed an index, HEAD, or working file")
	}
}

func TestCheckoutComparisonBeforeFirstCommit(t *testing.T) {
	testutil.IsolateFileGit(t)
	repo := t.TempDir()
	gitIn(t, repo, "init", "-qb", "main")
	writeRepoFile(t, repo, "staged.txt", "first version\n")
	gitIn(t, repo, "add", "staged.txt")
	writeRepoFile(t, repo, "untracked.bin", "\x00bin")
	writeRepoFile(t, repo, "oversized.txt", strings.Repeat("x", workspace.MaxDiffLineChars+1))
	indexPath := filepath.Join(repo, ".git", "index")
	before, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}

	srv := newFactoryTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	req := diffSubscribeMessage("all-initial", "all-initial", repo)
	req["compare"] = map[string]any{"mode": "all"}
	sendSessionFrame(t, ctx, ws, req)
	got := readSessionPayloadUntil(t, ctx, ws, "checkout.diff.subscribe.response", nil)
	files, ok := got["files"].([]any)
	if got["error"] != nil || !ok || len(files) != 3 {
		t.Fatalf("expected staged addition and untracked placeholders, got %v", got)
	}
	status := map[string]string{}
	for _, file := range files {
		header := file.(map[string]any)
		status[header["path"].(string)] = header["status"].(string)
		if header["isNew"] != true {
			t.Fatalf("initial changes must be additions: %v", header)
		}
	}
	if status["staged.txt"] != "ok" || status["untracked.bin"] != "binary" || status["oversized.txt"] != "too_large" {
		t.Fatalf("initial comparison statuses = %v", status)
	}
	after, err := os.ReadFile(indexPath)
	if err != nil || !slices.Equal(before, after) || runGitOut(t, repo, "symbolic-ref", "HEAD") != "refs/heads/main" {
		t.Fatalf("comparison changed the unborn checkout: %v", err)
	}
}

func TestCheckoutComparisonShowsFileFromInitialCommit(t *testing.T) {
	testutil.IsolateFileGit(t)
	repo := t.TempDir()
	gitIn(t, repo, "init", "-qb", "main")
	gitIn(t, repo, "config", "log.showRoot", "false")
	const file = "first file.txt"
	writeRepoFile(t, repo, file, "first commit\n")
	gitIn(t, repo, "add", file)
	gitIn(t, repo, "commit", "-qm", "initial")
	head := runGitOut(t, repo, "rev-parse", "HEAD")

	srv := newFactoryTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "checkout.commits.file_diff.request", "cwd": repo, "sha": head,
		"path": file, "requestId": "root-file",
	})
	got := readSessionPayloadUntil(t, ctx, ws, "checkout.commits.file_diff.response", nil)
	patch, ok := got["file"].(map[string]any)
	if got["error"] != nil || !ok || patch["path"] != file ||
		patch["isNew"] != true || patch["additions"] != float64(1) {
		t.Fatalf("initial commit preview must show the file as added, got %v", got)
	}
}
