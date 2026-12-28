package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestEditorSaveRejectsInvalidWriteRequests(t *testing.T) {
	f := newSessionScopeFixture(t)
	const name = "draft.txt"
	disk := filepath.Join(f.dirA, name)
	if err := os.WriteFile(disk, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id       string
		content  any
		encoding string
	}{
		{"bytes", "AP8=", "base64"},
		{"unknown", "text", "hex"},
		{"wrong-type", 123, ""},
		{"missing", nil, ""},
		{"unpaired", json.RawMessage(`"\ud800"`), ""},
		{"binary", "a\x00b", ""},
	} {
		req := map[string]any{
			"type": "fs.file.write.request", "requestId": tc.id, "cwd": f.dirA, "path": name,
			"expectedModifiedAt": "",
		}
		if tc.content != nil {
			req["content"] = tc.content
		}
		if tc.encoding != "" {
			req["contentEncoding"] = tc.encoding
		}
		sendSessionFrame(t, f.ctx, f.scopedWS, req)
		resp := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "fs.file.write.response", tc.id)
		result, _ := resp["result"].(map[string]any)
		if result["status"] != "error" || result["error"] == nil || result["error"] == "" {
			t.Fatalf("%s: %+v", tc.id, resp)
		}
		requireScopedFileBytes(t, disk, "original")
	}
}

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
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "fs.file.subscribe.request", "requestId": "subscribe", "subscriptionId": "watch", "cwd": f.dirA, "path": name,
	})
	sub := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "fs.file.subscribe.response", "subscribe")
	initial, _ := sub["initial"].(map[string]any)
	if initial["revision"] != revision {
		t.Fatalf("initial version = %+v", initial)
	}
	if err := os.Remove(disk); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "fs.file.write.request", "requestId": "save", "cwd": f.dirA, "path": name,
		"content": "local draft\r\n", "expectedModifiedAt": file["modifiedAt"], "expectedRevision": revision,
	})
	result, missing := readSaveAndObservation(t, f, "save", "conflict")
	if missing["status"] != "missing" {
		t.Fatalf("observed deletion = %+v", missing)
	}
	version, _ := result["version"].(map[string]any)
	if result["status"] != "conflict" || version["status"] != "missing" || version["path"] != name || version["cwd"] != f.dirA {
		t.Errorf("save after deletion = %+v", result)
	}
	if _, err := os.Lstat(disk); !os.IsNotExist(err) {
		t.Fatalf("deleted file was recreated, stat = %v", err)
	}

	// After the file is explicitly restored, the editor can save the draft
	// against a new version. The observer should publish that same revision.
	replacement := filepath.Join(f.dirA, "replacement")
	if err := os.WriteFile(replacement, []byte("restored"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, disk); err != nil {
		t.Fatal(err)
	}

	update := readUntilSessionType(t, f.ctx, f.scopedWS, "fs.file.update", "")
	ready, _ := update["version"].(map[string]any)
	restored, _ := ready["revision"].(string)
	if ready["status"] != "ready" || restored == "" || restored == revision {
		t.Fatalf("restored version = %+v", update)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "fs.file.write.request", "requestId": "retry", "cwd": f.dirA, "path": name,
		"content": "local draft\r\n", "expectedModifiedAt": ready["modifiedAt"], "expectedRevision": restored,
	})
	written, observed := readSaveAndObservation(t, f, "retry", "written")
	if written["revision"] == restored {
		t.Fatalf("unchanged revision: %+v", written)
	}
	requireScopedFileBytes(t, disk, "local draft\r\n")
	if observed["revision"] != written["revision"] || observed["status"] != "ready" {
		t.Fatalf("observed = %+v, saved = %+v", observed, written)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{"type": "fs.file.unsubscribe.request", "requestId": "close", "subscriptionId": "watch"})
	readSessionResponseForRequest(t, f.ctx, f.scopedWS, "fs.file.unsubscribe.response", "close")
}

// The poller can send an update before the write response. Keep both.
func readSaveAndObservation(t *testing.T, f *sessionScopeFixture, id, status string) (result, observed map[string]any) {
	t.Helper()
	for result == nil || observed == nil {
		_, frame, err := f.scopedWS.Read(f.ctx)
		if err != nil {
			t.Fatalf("%s: %v, result = %+v, observed = %+v", id, err, result, observed)
		}
		if resp, ok := matchSessionFrame(frame, "fs.file.write.response", ""); ok && resp["requestId"] == id {
			result, _ = resp["result"].(map[string]any)
			if result["status"] != status {
				t.Fatalf("%s: %+v", id, resp)
			}
		}
		if update, ok := matchSessionFrame(frame, "fs.file.update", ""); ok && update["subscriptionId"] == "watch" {
			observed, _ = update["version"].(map[string]any)
		}
	}
	return result, observed
}
