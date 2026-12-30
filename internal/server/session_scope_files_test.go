package server

import (
	"os"
	"path/filepath"
	"testing"
)

func testScopedDirectoryLinkDeletion(t *testing.T, createLink func(target, link string) error) {
	t.Helper()
	f := newSessionScopeFixture(t)
	target := filepath.Join(f.dirA, "target")
	link := filepath.Join(f.dirA, "alias")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := createLink(target, link); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "file.explorer.request", "requestId": "read_alias", "cwd": f.dirA, "mode": "file", "path": "alias/keep.txt",
	})
	kind, resp := readSessionResponseForTestRequest(t, f.ctx, f.scopedWS, "read_alias")
	file, _ := resp["file"].(map[string]any)
	if kind != "file.explorer.response" || file["path"] != "alias/keep.txt" || file["content"] != "keep" {
		t.Fatalf("read through directory link: %s %+v", kind, resp)
	}
	deleteScopedEntry(t, f, "alias")
	requireScopedFileBytes(t, sentinel, "keep")
}

func requireScopedFileBytes(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("read %s = %q, %v; want %q", path, got, err, want)
	}
}

func deleteScopedEntry(t *testing.T, f *sessionScopeFixture, path string) {
	t.Helper()
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "fs.entry.delete.request", "requestId": "delete", "cwd": f.dirA, "path": path,
	})
	kind, resp := readSessionResponseForTestRequest(t, f.ctx, f.scopedWS, "delete")
	if kind != "fs.entry.delete.response" || resp["success"] != true || resp["path"] != path {
		t.Fatalf("delete %s: %s %+v", path, kind, resp)
	}
	if _, err := os.Lstat(filepath.Join(f.dirA, path)); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed, got %v", path, err)
	}
}

func TestScopedExplorerDeletesOnlyNestedCopy(t *testing.T) {
	f := newSessionScopeFixture(t)
	const source = "notes/item.txt"
	const copyPath = "notes/item copy.txt"
	for root, contents := range map[string]string{f.dirA: "draft", f.dirB: "private"} {
		if err := os.Mkdir(filepath.Join(root, "notes"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, source), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(f.dirB, source)
	expectScopedAccessDenied(t, f, map[string]any{
		"type": "file.explorer.request", "requestId": "denied", "mode": "file", "cwd": f.dirB, "path": source,
	})

	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "file.explorer.request", "requestId": "read", "mode": "file", "cwd": f.dirA, "path": source,
	})
	read := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "file.explorer.response", "read")
	file, _ := read["file"].(map[string]any)
	modified, _ := file["modifiedAt"].(string)
	if file["content"] != "draft" || modified == "" {
		t.Fatalf("read nested file: %+v", read)
	}

	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "fs.file.write.request", "requestId": "save", "cwd": f.dirA, "path": source,
		"content": "saved", "expectedModifiedAt": modified,
	})
	write := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "fs.file.write.response", "save")
	result, _ := write["result"].(map[string]any)
	if result["status"] != "written" {
		t.Fatalf("save nested file: %+v", write)
	}
	requireScopedFileBytes(t, outside, "private")

	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "fs.entry.duplicate.request", "requestId": "copy", "cwd": f.dirA, "path": source,
	})
	dup := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "fs.entry.duplicate.response", "copy")
	if dup["success"] != true || dup["duplicatedPath"] != copyPath {
		t.Fatalf("duplicate nested file: %+v", dup)
	}
	requireScopedFileBytes(t, filepath.Join(f.dirA, copyPath), "saved")
	if _, err := os.Lstat(filepath.Join(f.dirB, copyPath)); !os.IsNotExist(err) {
		t.Fatalf("unexpected sibling copy stat: %v", err)
	}

	deleteScopedEntry(t, f, copyPath)
	requireScopedFileBytes(t, filepath.Join(f.dirA, source), "saved")
	requireScopedFileBytes(t, outside, "private")
}

func TestScopedExplorerLiteralEntry(t *testing.T) {
	if filepath.Separator == '\\' {
		t.Skip("requires distinct trailing spaces")
	}
	f := newSessionScopeFixture(t)
	const plain = "雪.txt"
	for _, name := range []string{" 雪.txt ", "   "} {
		for path, data := range map[string]string{plain: "plain", name: "selected"} {
			if err := os.WriteFile(filepath.Join(f.dirA, path), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{"type": "file.explorer.request", "requestId": "read", "mode": "file", "cwd": f.dirA, "path": name})
		read := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "file.explorer.response", "read")
		file, _ := read["file"].(map[string]any)
		if file["path"] != name || file["content"] != "selected" {
			t.Fatalf("read %q: %+v", name, read)
		}
		sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{"type": "fs.file.write.request", "requestId": "save", "cwd": f.dirA, "path": name, "expectedModifiedAt": file["modifiedAt"], "expectedRevision": file["revision"], "content": "changed"})
		write := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "fs.file.write.response", "save")
		result, _ := write["result"].(map[string]any)
		if result["status"] != "written" {
			t.Fatalf("save %q: %+v", name, write)
		}
		requireScopedFileBytes(t, filepath.Join(f.dirA, name), "changed")
		requireScopedFileBytes(t, filepath.Join(f.dirA, plain), "plain")
	}
}
