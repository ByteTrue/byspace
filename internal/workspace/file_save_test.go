package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const draftName = "draft.txt"

func openDraft(t *testing.T) (string, *FileContent) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, draftName), []byte("one\r\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	file, err := ReadFile(root, draftName)
	if err != nil {
		t.Fatal(err)
	}
	return root, file
}

func requireOnlyDraft(t *testing.T, root, want string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != draftName {
		t.Fatalf("expected only draft, got %v, %v", entries, err)
	}
	got, err := os.ReadFile(filepath.Join(root, draftName))
	if err != nil || string(got) != want {
		t.Fatalf("draft bytes differ (got %d, want %d), read error = %v", len(got), len(want), err)
	}
}

func TestEditorSaveByteLimit(t *testing.T) {
	root, file := openDraft(t)
	exact := strings.Repeat("é", 512*1024)
	result := WriteFile(root, draftName, exact+"x", file.ModifiedAt, "")
	if result.Status != "error" || result.Error != "File is too large to edit" {
		t.Fatalf("oversize draft = %+v", result)
	}
	requireOnlyDraft(t, root, "one\r\n")
	result = WriteFile(root, draftName, exact, "", file.Revision)
	if result.Status != "written" || result.Size != 1048576 {
		t.Fatalf("exact limit = %+v", result)
	}
	requireOnlyDraft(t, root, exact)
	result = WriteFile(root, draftName, "", "", result.Revision)
	if result.Status != "written" || result.Size != 0 {
		t.Fatalf("emptying limit-sized file = %+v", result)
	}
	requireOnlyDraft(t, root, "")
}

func TestEditorSaveRefusesNonEditableText(t *testing.T) {
	const tooLarge = "File is too large to edit"
	const binary = "Binary files cannot be edited"
	prefix := strings.Repeat("a", 8192)
	for _, tc := range []struct{ name, disk, draft, want string }{
		{"oversize disk", strings.Repeat("a", 1048577), "small", tooLarge},
		{"invalid disk suffix", prefix + "\xff", "small", binary},
		{"binary disk suffix", prefix + "\x00", "small", binary},
		{"control bytes on disk", "abc\x01\x02", "small", binary},
		{"invalid draft", "old", "a\xff", binary},
		{"binary draft", "old", "a\x00b", binary},
		{"control bytes in draft", "old", "abc\x7f\x01", binary},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, draftName), []byte(tc.disk), 0o600); err != nil {
				t.Fatal(err)
			}
			version := StatFileVersion(root, draftName)
			if version.Status != "ready" {
				t.Fatalf("version = %+v", version)
			}
			checked := WriteFile(root, draftName, tc.draft, "", version.Revision)
			requireRefusedSave(t, checked, tc.want)
			requireOnlyDraft(t, root, tc.disk)
			unconditional := WriteFile(root, draftName, tc.draft, "", "")
			requireRefusedSave(t, unconditional, tc.want)
			requireOnlyDraft(t, root, tc.disk)
		})
	}
}

func requireRefusedSave(t *testing.T, result FileWriteResult, want string) {
	t.Helper()
	if result.Status != "error" || result.Error != want {
		t.Fatalf("save = %+v, want error %q", result, want)
	}
}

func TestEditorSaveUnconditionalCreateAndOverwrite(t *testing.T) {
	root := t.TempDir()
	if result := WriteFile(root, draftName, "\x00", "", ""); result.Status != "error" {
		t.Fatalf("binary create = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(root, draftName)); !os.IsNotExist(err) {
		t.Fatalf("refused create left an entry: %v", err)
	}
	// Exactly 30% control bytes is still text.
	const text = "abcdefg\x01\x02\x03"
	for _, content := range []string{text, "plain\t\r\n"} {
		if result := WriteFile(root, draftName, content, "", ""); result.Status != "written" {
			t.Fatalf("unconditional write = %+v", result)
		}
		requireOnlyDraft(t, root, content)
	}
}

func TestEditorSaveRejectsSameSizeAndTimestampEdit(t *testing.T) {
	root, file := openDraft(t)
	path := filepath.Join(root, draftName)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("two\r\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	now := StatFileVersion(root, draftName)
	if now.ModifiedAt != file.ModifiedAt || now.Size != file.Size {
		t.Fatalf("fixture changed stamp: %+v", now)
	}
	result := WriteFile(root, draftName, "local", file.ModifiedAt, file.Revision)
	if result.Status != "conflict" || result.Version == nil || *result.Version != now || now.Revision == file.Revision {
		t.Errorf("stale save = %+v, disk = %+v", result, now)
	}
	requireOnlyDraft(t, root, "two\r\n")
}

func TestEditorSaveReplacesOnlyTargetAndPreservesMode(t *testing.T) {
	root, file := openDraft(t)
	path := filepath.Join(root, draftName)
	if err := os.Chmod(path, 0o750); err != nil {
		t.Fatal(err)
	}
	// Stat the open handle so Windows captures the old identity before rename.
	original, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	before, err := original.Stat()
	original.Close()
	if err != nil {
		t.Fatal(err)
	}
	const content = "\ufefffirst\r\nsecond\r\n"
	result := WriteFile(root, draftName, content, file.ModifiedAt, file.Revision)
	if result.Status != "written" {
		t.Fatalf("save = %+v", result)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(before, after) {
		t.Error("save modified the original file in place")
	}
	if before.Mode() != after.Mode() {
		t.Errorf("mode changed from %v to %v", before.Mode(), after.Mode())
	}
	requireOnlyDraft(t, root, content)
	version := StatFileVersion(root, draftName)
	if result.Revision != version.Revision || result.Size != version.Size || result.ModifiedAt != version.ModifiedAt {
		t.Fatalf("save = %+v, version = %+v", result, version)
	}
}

func TestEditorSaveFailureLeavesOriginalAndNoTemporaryFiles(t *testing.T) {
	for _, step := range []string{"write", "rename"} {
		t.Run(step, func(t *testing.T) { testSaveFailure(t, step) })
	}
}

func testSaveFailure(t *testing.T, step string) {
	root, file := openDraft(t)
	failure := errors.New(step + " failed")
	ops := saveOps{write: (*os.File).WriteString, rename: (*os.Root).Rename}
	if step == "write" {
		ops.write = func(f *os.File, content string) (int, error) {
			n, err := f.WriteString(content[:1])
			if err != nil {
				return n, err
			}
			return n, failure
		}
	} else {
		ops.rename = func(*os.Root, string, string) error { return failure }
	}
	result := saveFile(root, draftName, "local", file.ModifiedAt, file.Revision, ops)
	if result.Status != "error" || result.Error != failure.Error() {
		t.Fatalf("storage failure: %+v", result)
	}
	requireOnlyDraft(t, root, file.Content)
}

func TestEditorSaveRechecksBeforeCommit(t *testing.T) {
	for _, change := range []string{"delete", "replace", "binary"} {
		t.Run(change, func(t *testing.T) { testChangeDuringSave(t, change) })
	}
}

func testChangeDuringSave(t *testing.T, change string) {
	root, file := openDraft(t)
	path := filepath.Join(root, draftName)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	write := func(f *os.File, content string) (int, error) {
		n, err := f.WriteString(content)
		if err != nil {
			return n, err
		}
		if change == "delete" {
			return n, os.Remove(path)
		}
		if change == "binary" {
			return n, os.WriteFile(path, []byte("a\x00b"), 0o640)
		}
		if err := os.WriteFile(path, []byte("two\r\n"), 0o640); err != nil {
			return n, err
		}
		return n, os.Chtimes(path, before.ModTime(), before.ModTime())
	}
	result := saveFile(root, draftName, "local", file.ModifiedAt, file.Revision, saveOps{write: write, rename: (*os.Root).Rename})
	if change == "binary" {
		if result.Status != "error" || result.Error != "Binary files cannot be edited" {
			t.Fatalf("save after binary replacement = %+v", result)
		}
		requireOnlyDraft(t, root, "a\x00b")
		return
	}
	disk := StatFileVersion(root, draftName)
	if result.Status != "conflict" || result.Version == nil || *result.Version != disk {
		t.Fatalf("save after %s = %+v, disk = %+v", change, result, disk)
	}
	if change == "delete" {
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 0 {
			t.Fatalf("expected empty directory: %v, %v", entries, err)
		}
	} else {
		requireOnlyDraft(t, root, "two\r\n")
	}
}

func TestEditorSaveConcurrentDraftsHaveOneWinner(t *testing.T) {
	root, file := openDraft(t)
	type attempt struct {
		content string
		result  FileWriteResult
	}
	staged := make(chan struct{}, 2)
	release := make(chan struct{})
	done := make(chan attempt, 2)
	ops := saveOps{rename: (*os.Root).Rename, write: func(f *os.File, content string) (int, error) {
		n, err := f.WriteString(content)
		staged <- struct{}{}
		<-release
		return n, err
	}}
	for _, content := range []string{"left", "right"} {
		go func() {
			done <- attempt{content, saveFile(root, draftName, content, file.ModifiedAt, file.Revision, ops)}
		}()
	}
	for range 2 {
		select {
		case <-staged:
		case early := <-done:
			close(release)
			<-done
			t.Fatalf("save returned before staging: %+v", early)
		}
	}
	close(release)
	first, second := <-done, <-done
	if first.result.Status != "written" {
		first, second = second, first
	}
	if first.result.Status != "written" || second.result.Status != "conflict" {
		t.Fatalf("saves: %+v, %+v", first, second)
	}
	if second.result.Version == nil || second.result.Version.Revision != first.result.Revision {
		t.Fatalf("loser did not receive winning revision: %+v", second)
	}
	requireOnlyDraft(t, root, first.content)
}

func TestEditorSaveThroughDirectoryLinkKeepsLink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "notes")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, draftName), []byte("old"), 0o640); err != nil {
		t.Fatal(err)
	}
	linkWorkspaceDir(t, root, "notes", "alias")
	file, err := ReadFile(root, "alias/"+draftName)
	if err != nil {
		t.Fatal(err)
	}
	result := WriteFile(root, file.Path, "new", file.ModifiedAt, file.Revision)
	if result.Status != "written" {
		t.Fatalf("linked save: %+v", result)
	}
	requireOnlyDraft(t, target, "new")
	if _, err := os.Readlink(filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
}
