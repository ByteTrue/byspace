package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceEntryProtectsCanonicalRoot(t *testing.T) {
	root := t.TempDir()
	keep := filepath.Join(root, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkWorkspaceDir(t, root, ".", "home")
	for _, name := range []string{".", "home"} {
		if err := DeleteEntry(root, name); err == nil {
			t.Errorf("delete accepted workspace root %q", name)
		}
		if _, err := DuplicateEntry(root, name); err == nil {
			t.Errorf("duplicate accepted workspace root %q", name)
		}
		if _, err := RenameEntry(root, name, "changed"); err == nil {
			t.Errorf("rename accepted workspace root %q", name)
		}
		if _, err := os.Lstat(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.ReadFile(keep); err != nil || string(got) != "keep" {
		t.Fatalf("root content = %q, %v", got, err)
	}
}

func TestWorkspaceEntryKeepsRequestedNameThroughDirectoryLink(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "project", "notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	linkWorkspaceDir(t, base, "project", "workspace")
	root := filepath.Join(base, "workspace")
	linkWorkspaceDir(t, root, "notes", "alias")

	name, err := CreateEntry(root, "alias/new", "item.txt", "file")
	if err != nil || name != "alias/new/item.txt" {
		t.Fatalf("create = %q, %v", name, err)
	}
	if result := WriteFile(root, name, "draft", "", ""); result.Status != "written" {
		t.Fatalf("save = %+v", result)
	}
	file, err := ReadFile(root, name)
	if err != nil || file.Path != name || file.Content != "draft" {
		t.Fatalf("read = %+v, %v", file, err)
	}
	dir, err := ListDirectory(root, "alias/new")
	if err != nil || len(dir.Entries) != 1 || dir.Entries[0].Path != name {
		t.Fatalf("list = %+v, %v", dir, err)
	}
	copied, err := DuplicateEntry(root, name)
	if err != nil || copied != "alias/new/item copy.txt" {
		t.Fatalf("copy = %q, %v", copied, err)
	}
	renamed, err := RenameEntry(root, copied, "renamed.txt")
	if err != nil || renamed != "alias/new/renamed.txt" {
		t.Fatalf("rename = %q, %v", renamed, err)
	}
	if err := DeleteEntry(root, renamed); err != nil {
		t.Fatal(err)
	}
	if err := DeleteEntry(root, "alias"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "alias")); !os.IsNotExist(err) {
		t.Fatalf("link still present: %v", err)
	}
	remaining := filepath.Join(base, "project", "notes", "new", "item.txt")
	if data, err := os.ReadFile(remaining); err != nil || string(data) != "draft" {
		t.Fatalf("remaining content = %q, %v", data, err)
	}
}

func TestWorkspaceEntryInvalidNameLeavesDirectoryUnchanged(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RenameEntry(root, "keep.txt", ".."); err == nil {
		t.Fatal("rename accepted invalid name")
	}
	if _, err := CreateEntry(root, "unused/child", "..", "directory"); err == nil {
		t.Fatal("create accepted invalid name")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != "keep.txt" {
		t.Fatalf("unexpected directory contents: %v, %v", entries, err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "keep.txt")); err != nil || string(got) != "keep" {
		t.Fatalf("content = %q, %v", got, err)
	}
}

func TestWorkspaceEntryRemovesLinkAfterTargetIsGone(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "notes")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	linkWorkspaceDir(t, root, "notes", "alias")
	keep := filepath.Join(root, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := DeleteEntry(root, "alias"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "alias")); !os.IsNotExist(err) {
		t.Fatalf("link still present: %v", err)
	}
	if got, err := os.ReadFile(keep); err != nil || string(got) != "keep" {
		t.Fatalf("sibling content = %q, %v", got, err)
	}
}

func TestWorkspaceEntrySkipsUnrepresentableName(t *testing.T) {
	if filepath.Separator == '\\' {
		t.Skip("requires raw Unix names")
	}
	root := t.TempDir()
	const invalid = "bad\xff"
	const valid = "bad\ufffd"
	for _, name := range []string{invalid, valid} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	listing, err := ListDirectory(root, ".")
	if err != nil || len(listing.Entries) != 1 || listing.Entries[0].Path != valid {
		t.Fatalf("ambiguous listing: %+v, %v", listing, err)
	}
	if _, err := ReadFile(root, invalid); err == nil {
		t.Fatal("accepted a path that JSON cannot represent")
	}
}
