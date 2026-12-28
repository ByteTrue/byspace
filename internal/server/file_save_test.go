package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEditorSaveReportsMissingWithoutRecreatingFile(t *testing.T) {
	f := newSessionScopeFixture(t)
	const name = "draft.txt"
	disk := filepath.Join(f.dirA, name)
	if err := os.WriteFile(disk, []byte("initial\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "file.explorer.request", "requestId": "open", "cwd": f.dirA, "path": name, "mode": "file",
	})
	opened := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "file.explorer.response", "open")
	file, _ := opened["file"].(map[string]any)
	revision, _ := file["revision"].(string)
	if revision == "" || file["content"] != "initial\r\n" {
		t.Fatalf("open: %+v", opened)
	}
	if err := os.Remove(disk); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "fs.file.write.request", "requestId": "save", "cwd": f.dirA, "path": name,
		"content": "local draft\r\n", "expectedModifiedAt": file["modifiedAt"], "expectedRevision": revision,
	})
	saved := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "fs.file.write.response", "save")
	result, _ := saved["result"].(map[string]any)
	version, _ := result["version"].(map[string]any)
	if result["status"] != "conflict" || version["status"] != "missing" || version["path"] != name || version["cwd"] != f.dirA {
		t.Errorf("save after deletion = %+v", saved)
	}
	if _, err := os.Lstat(disk); !os.IsNotExist(err) {
		t.Fatalf("deleted file was recreated, stat = %v", err)
	}

	// After the file is explicitly restored, the editor can save the draft
	// against a new version. The observer should publish that same revision.
	if err := os.WriteFile(disk, []byte("restored"), 0o600); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "fs.file.subscribe.request", "requestId": "subscribe", "subscriptionId": "watch", "cwd": f.dirA, "path": name,
	})
	sub := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "fs.file.subscribe.response", "subscribe")
	initial, _ := sub["initial"].(map[string]any)
	restored, _ := initial["revision"].(string)
	if initial["status"] != "ready" || restored == "" || restored == revision {
		t.Fatalf("restored version = %+v", sub)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "fs.file.write.request", "requestId": "retry", "cwd": f.dirA, "path": name,
		"content": "local draft\r\n", "expectedModifiedAt": initial["modifiedAt"], "expectedRevision": restored,
	})
	retry := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "fs.file.write.response", "retry")
	written, _ := retry["result"].(map[string]any)
	if written["status"] != "written" || written["revision"] == restored {
		t.Fatalf("retry = %+v", retry)
	}
	requireScopedFileBytes(t, disk, "local draft\r\n")
	f.srv.PollSubscriptionsOnce(f.ctx)
	update := readUntilSessionType(t, f.ctx, f.scopedWS, "fs.file.update", "")
	observed, _ := update["version"].(map[string]any)
	if update["subscriptionId"] != "watch" || observed["revision"] != written["revision"] || observed["status"] != "ready" {
		t.Fatalf("observed = %+v, saved = %+v", update, written)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{"type": "fs.file.unsubscribe.request", "requestId": "close", "subscriptionId": "watch"})
	readSessionResponseForRequest(t, f.ctx, f.scopedWS, "fs.file.unsubscribe.response", "close")
}
