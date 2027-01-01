package main_test

import (
	"encoding/base64"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExplorerSharedFiles(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	read := record{"type": "file_explorer_request", "cwd": filepath.ToSlash(root), "mode": "file", "path": "note.txt"}
	if rpc(t, c, read, "file_explorer_response")["error"] == nil {
		t.Fatal("unselected directory")
	}
	for _, title := range []string{"first", "second"} {
		rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}, "title": title}, "workspace.create.response")
	}
	got := rpc(t, c, read, "file_explorer_response")["file"].(record)
	if got["content"] != "hello" || got["kind"] != "text" || got["revision"] == nil {
		t.Fatal(got)
	}
	for _, p := range []string{"../note.txt", "/note.txt", "sub/../../note.txt"} {
		read["path"] = p
		if rpc(t, c, read, "file_explorer_response")["error"] == nil {
			t.Fatal(p)
		}
	}
	list := rpc(t, c, record{"type": "file_explorer_request", "cwd": root, "mode": "list"}, "file_explorer_response")
	if len(list["directory"].(record)["entries"].([]any)) != 1 {
		t.Fatal(list)
	}
}
func TestExplorerConflict(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	other, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	name := filepath.Join(root, "note")
	if e := os.WriteFile(name, []byte("hello"), 0600); e != nil {
		t.Fatal(e)
	}
	for _, title := range []string{"writer", "observer"} {
		rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}, "title": title}, "workspace.create.response")
	}
	sub := rpc(t, other, record{"type": "fs.file.subscribe.request", "cwd": root, "path": "note", "subscriptionId": "1"}, "fs.file.subscribe.response")["initial"].(record)
	write := record{"type": "fs.file.write.request", "cwd": root, "path": "note", "content": "first", "expectedRevision": sub["revision"], "expectedModifiedAt": sub["modifiedAt"]}
	saved := rpc(t, c, write, "fs.file.write.response")["result"].(record)
	if saved["status"] != "written" {
		t.Fatal(saved)
	}
	if update := receive(t, other)["message"].(record)["payload"].(record); update["version"].(record)["revision"] != saved["revision"] {
		t.Fatal(update)
	}
	write["content"] = "stale"
	if conflict := rpc(t, other, write, "fs.file.write.response")["result"].(record); conflict["status"] != "conflict" || conflict["version"].(record)["revision"] != saved["revision"] {
		t.Fatal(conflict)
	}
	if b, e := os.ReadFile(name); e != nil || string(b) != "first" {
		t.Fatal(e, string(b))
	}
	if e := os.Remove(name); e != nil {
		t.Fatal(e)
	}
	if update := receive(t, other)["message"].(record)["payload"].(record); update["version"].(record)["status"] != "missing" {
		t.Fatal(update)
	}
}
func TestExplorerTransfer(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")
	if err := os.WriteFile(filepath.Join(root, "x.html"), []byte("<script>untrusted</script>"), 0600); err != nil {
		t.Fatal(err)
	}
	token := func() string {
		out := rpc(t, c, record{"type": "file_download_token_request", "cwd": root, "path": "x.html"}, "file_download_token_response")
		return "http://" + addr + "/api/files/download?token=" + out["token"].(string)
	}
	url := token()
	fetch := func(url string, status int) {
		r, e := http.Get(url)
		if e != nil {
			t.Fatal(e)
		}
		defer r.Body.Close()
		if r.StatusCode != status {
			t.Fatal(r.Status)
		}
		if status == 200 {
			b, _ := io.ReadAll(r.Body)
			if !strings.HasPrefix(r.Header.Get("Content-Disposition"), "attachment") || string(b) != "<script>untrusted</script>" {
				t.Fatal(r.Header)
			}
		}
	}
	fetch(url, 200)
	fetch(url, 403)
	url = token()
	if err := os.WriteFile(filepath.Join(root, "x.html"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	fetch(url, 409)
	send(t, c, record{"type": "session", "message": record{"type": "file_explorer_request", "mode": "file", "cwd": root, "path": "x.html", "acceptBinary": true, "requestId": "r"}})
	for _, op := range []byte{16, 17, 18} {
		typ, b, e := c.ReadMessage()
		if e != nil || typ != 2 || len(b) < 3 || b[0] != op || b[1] != 1 || b[2] != 'r' || op == 17 && string(b[3:]) != "changed" {
			t.Fatal(e, string(b))
		}
	}
}
func TestExplorerUpload(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")["workspace"].(record)
	var file record
	for _, payload := range []string{"cut", "proof"} {
		send(t, c, record{"type": "session", "message": record{"type": "file.upload.request", "fileName": "note.txt", "mimeType": "text/plain", "size": 5, "modifiedAt": "now", "requestId": "x"}})
		meta := []byte(`{"mime":"text/plain","encoding":"binary","fileName":"note.txt","size":5,"modifiedAt":"now"}`)
		for _, frame := range [][]byte{append([]byte{16, 1, 'x', 0, byte(len(meta))}, meta...), append([]byte{17, 1, 'x'}, payload...), {18, 1, 'x'}} {
			if e := c.WriteMessage(2, frame); e != nil {
				t.Fatal(e)
			}
		}
		out := receive(t, c)["message"].(record)
		if out["type"] != "file.upload.response" {
			t.Fatal(out)
		}
		body := out["payload"].(record)
		if payload == "cut" {
			if body["file"] != nil || body["error"] == nil {
				t.Fatal(body)
			}
			continue
		}
		file = body["file"].(record)
		if b, e := os.ReadFile(file["path"].(string)); e != nil || string(b) != "proof" {
			t.Fatal(body, e)
		}
	}
	req := record{"type": "agent.create.request", "workspaceId": w["id"], "agentId": "21f332ae-77a7-4b22-bd19-780710628aa0", "config": record{"provider": "codex", "cwd": root, "modeId": "read-only"}, "initialPrompt": "verify", "clientMessageId": "first", "attachments": []record{file, {"type": "text", "mimeType": "text/plain", "text": "context 660"}}}
	got := rpc(t, c, req, "agent.create.response")
	if got["error"] != nil || got["agent"].(record)["lastError"] != "Received proof and context" {
		t.Fatal(got)
	}
	file["path"] = filepath.Join(root, "other")
	res := rpc(t, c, record{"type": "send_agent_message_request", "agentId": req["agentId"], "text": "verify", "attachments": []record{file}}, "send_agent_message_response")
	if res["accepted"] != false || res["error"] != "Invalid attachment" {
		t.Fatal(res)
	}
}

func TestExplorerRankedSearch(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		if err := os.Mkdir(filepath.Join(root, name+"-project-search-output"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "pso"), 0755); err != nil {
		t.Fatal(err)
	}
	rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")
	search := rpc(t, c, record{"type": "directory_suggestions_request", "cwd": filepath.ToSlash(root), "query": "pso", "limit": 1}, "directory_suggestions_response")
	if list := search["directories"].([]any); len(list) != 1 || list[0] != "pso" {
		t.Fatal(search)
	}
}

func TestExplorerEntries(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")
	entry := func(kind, name, parent, typ string, ok bool) record {
		response := rpc(t, c, record{"type": "fs.entry." + kind + ".request", "cwd": root, "parentPath": parent, "path": parent, "name": name, "kind": typ}, "fs.entry."+kind+".response")
		if response["success"] != ok {
			t.Fatal(response)
		}
		return response
	}
	entry("create", "docs", ".", "directory", true)
	entry("create", "note.txt", "docs", "file", true)
	entry("create", "../other", "docs", "file", false)
	if dup := entry("duplicate", "", "docs/note.txt", "", true); dup["duplicatedPath"] != "docs/note copy.txt" {
		t.Fatal(dup)
	}
	if collision := entry("rename", "note.txt", "docs/note copy.txt", "", false); collision["error"] != `"note.txt" already exists` {
		t.Fatal(collision)
	}
	entry("rename", "brief.txt", "docs/note copy.txt", "", true)
	search := rpc(t, c, record{"type": "directory_suggestions_request", "cwd": root, "includeFiles": true, "query": "brf"}, "directory_suggestions_response")
	if list := search["entries"].([]any); len(list) != 1 || list[0].(record)["path"] != "docs/brief.txt" {
		t.Fatal(search)
	}
	entry("delete", "", "docs", "", true)
	entry("delete", "", ".", "", false)
	if _, e := os.Stat(filepath.Join(root, "docs")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
}

func TestExplorerIconAndPermissions(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")["workspace"].(record)
	invite := rpc(t, c, record{"type": "access.invitation.create.request", "targetKind": "new_account", "targetLabel": "Reader", "targetPermissions": []string{"daemon.read", "workspace.read"}}, "access.invitation.create.response")
	reader, _ := invited(t, addr, invite["token"])
	// Discovery validates the full PNG, including the IDAT checksum.
	png := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+ip1sAAAAASUVORK5CYII="
	b, _ := base64.StdEncoding.DecodeString(png)
	if e := os.WriteFile(filepath.Join(root, "favicon.png"), b, 0600); e != nil {
		t.Fatal(e)
	}
	icon := rpc(t, reader, record{"type": "project_icon_request", "cwd": filepath.ToSlash(root)}, "project_icon_response")
	if found, ok := icon["icon"].(record); !ok || found["data"] != png {
		t.Fatal(icon)
	}
	for _, typ := range []string{"file.upload.request", "fs.file.write.request", "fs.entry.delete.request", "project.icon.set.request"} {
		if got := rpc(t, reader, record{"type": typ, "path": "favicon.png", "cwd": root, "projectId": w["projectId"]}, "rpc_error"); got["code"] != "permission_denied" {
			t.Fatal(got)
		}
	}
	if got := rpc(t, reader, record{"type": "file_explorer_request", "cwd": root, "path": "favicon.png", "maxBytes": 2, "mode": "file"}, "file_explorer_response"); got["error"] != "File is too large to display" {
		t.Fatal(got)
	}
	if e := os.Symlink(t.TempDir(), filepath.Join(root, "link")); e == nil {
		if got := rpc(t, reader, record{"type": "file_explorer_request", "cwd": root, "path": "link", "mode": "list"}, "file_explorer_response"); got["error"] == nil {
			t.Fatal(got)
		}
	}
}
func TestExplorerImageHistory(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	second, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	png := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII="
	req := record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "idempotencyKey": "image", "agent": record{"config": record{"provider": "codex", "cwd": ""}, "initialPrompt": "check image", "images": []record{{"data": png, "mimeType": "image/png"}}}}
	created := rpc(t, c, req, "workspace.create.response")
	agent := created["agent"].(record)
	if agent["lastError"] != "Image received" {
		t.Fatal(agent)
	}
	timeline := rpc(t, c, record{"type": "fetch_agent_timeline_request", "agentId": agent["id"]}, "fetch_agent_timeline_response")
	img := timeline["entries"].([]any)[0].(record)["item"].(record)["images"].([]any)[0].(record)
	name := img["path"].(string)
	read := record{"type": "file_explorer_request", "mode": "file", "cwd": filepath.VolumeName(name) + "/", "path": name}
	if out := rpc(t, second, read, "file_explorer_response"); out["error"] == nil {
		t.Fatal(out)
	}
	out := rpc(t, c, read, "file_explorer_response")
	if out["error"] != nil || out["file"].(record)["content"] != png {
		t.Fatal(out)
	}
}

func TestExplorerWriteLimit(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")
	if e := os.WriteFile(filepath.Join(root, "note"), []byte("start"), 0600); e != nil {
		t.Fatal(e)
	}
	file := rpc(t, c, record{"type": "file_explorer_request", "cwd": root, "path": "note", "mode": "file"}, "file_explorer_response")["file"].(record)
	req := record{"type": "fs.file.write.request", "cwd": root, "path": "note", "expectedModifiedAt": file["modifiedAt"], "expectedRevision": file["revision"], "content": strings.Repeat("z", 1<<20+1)}
	if out := rpc(t, c, req, "fs.file.write.response")["result"].(record); out["error"] != "File is too large to edit" {
		t.Fatal(out)
	}
	req["content"] = strings.Repeat("z", 1<<20)
	if out := rpc(t, c, req, "fs.file.write.response")["result"].(record); out["status"] != "written" {
		t.Fatal(out)
	}
}

func TestExplorerTrackedRename(t *testing.T) {
	f := newWorktreeFixture(t)
	f.create(record{"kind": "directory", "path": f.root})
	out := rpc(t, f.c, record{"type": "fs.entry.rename.request", "cwd": f.root, "path": "app/example.txt", "name": "renamed.txt"}, "fs.entry.rename.response")
	if out["success"] != true || f.git("ls-files") != "app/renamed.txt" {
		t.Fatal(out)
	}
}

func TestExplorerLinkedOutside(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")
	other := filepath.Join(t.TempDir(), "other")
	if e := os.WriteFile(other, []byte("unselected"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Link(other, filepath.Join(root, "linked")); e != nil {
		t.Skip(e)
	}
	if got := rpc(t, c, record{"type": "file_explorer_request", "cwd": root, "path": "linked", "mode": "file"}, "file_explorer_response"); got["error"] == nil {
		t.Fatal("linked data exposed")
	}
}

func TestExplorerQueuedAttachment(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	created := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "idempotencyKey": "queue", "agent": record{"config": record{"provider": "codex", "cwd": ""}, "initialPrompt": "wait for approval", "clientMessageId": "first"}}, "workspace.create.response")
	id := created["agent"].(record)["id"]
	attachment := record{"type": "text", "mimeType": "text/plain", "text": "Workspace file: test.txt\nLines: 2-4"}
	req := record{"type": "send_agent_message_request", "agentId": id, "messageId": "quoted", "activeTurnBehavior": "queue", "text": "Review this", "attachments": []record{attachment}}
	sendDraft := func() record { return rpc(t, c, req, "send_agent_message_response") }
	for range 2 {
		if out := sendDraft(); out["deliveryStatus"] != "queued" {
			t.Fatal(out)
		}
	}
	attachment["text"] = "changed"
	if out := sendDraft(); out["error"] != "message_id_conflict" {
		t.Fatal(out)
	}
	attachment["text"] = "Workspace file: test.txt\nLines: 2-4"
	snapshot := func() record {
		return rpc(t, c, record{"type": "agent.queue.sync.request", "args": record{"agentId": id}}, "agent.queue.sync.response")["snapshot"].(record)
	}
	if items := snapshot()["items"].([]any); len(items) != 1 || items[0].(record)["value"].(record)["attachments"].([]any)[0].(record)["text"] != attachment["text"] {
		t.Fatal(items)
	}
	if r := rpc(t, c, record{"type": "cancel_agent_request", "agentId": id}, "cancel_agent_response"); r["error"] != nil {
		t.Fatal(r)
	}
	if q := snapshot(); q["meta"].(record)["held"] != true || len(q["items"].([]any)) != 1 {
		t.Fatal(q)
	}
	if out := rpc(t, c, record{"type": "agent.queue.withdraw.request", "agentId": id, "messageId": "quoted"}, "agent.queue.withdraw.response"); out["withdrawn"] != true {
		t.Fatal(out)
	}
	if out := sendDraft(); out["accepted"] != false {
		t.Fatal("withdrawn attachment replay", out)
	}
	if q := snapshot(); len(q["items"].([]any)) != 0 {
		t.Fatal(q)
	}
	for _, v := range f.ok("agent", "logs", id.(string))["entries"].([]any) {
		if v.(record)["item"].(record)["messageId"] == "quoted" {
			t.Fatal("cancelled attachment dispatched")
		}
	}
}

func TestExplorerDeniedTurnKeepsPendingAttachment(t *testing.T) {
	f, a, b, id := conversation(t, "wait for approval")
	for i := 0; i < 120; i++ {
		s := rpc(t, b, record{"type": "fetch_agent_request", "agentId": id}, "fetch_agent_response")["agent"].(record)
		if len(s["pendingPermissions"].([]any)) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	req := record{"type": "send_agent_message_request", "agentId": id, "messageId": "not-yet", "activeTurnBehavior": "queue", "text": "Review", "attachments": []record{{"type": "text", "mimeType": "text/plain", "text": "Workspace file: docs/brief.txt"}}}
	if r := rpc(t, b, req, "send_agent_message_response"); r["deliveryStatus"] != "queued" {
		t.Fatal(r)
	}
	send(t, a, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": "permission-cmd", "response": record{"behavior": "deny"}}})
	if got := receive(t, a)["message"].(record); got["type"] != "agent_permission_resolved" {
		t.Fatal(got)
	}
	rpc(t, b, record{"type": "wait_for_finish_request", "agentId": id, "timeoutMs": 3000}, "wait_for_finish_response")
	if q := queue(t, b, id); q["meta"].(record)["held"] != true || len(q["items"].([]any)) != 1 {
		t.Fatal(q)
	}
	for _, v := range f.ok("agent", "logs", id)["entries"].([]any) {
		if v.(record)["item"].(record)["messageId"] == "not-yet" {
			t.Fatal("attachment dispatched after denial")
		}
	}
}

func TestExplorerQueuedImageRevocation(t *testing.T) {
	f, addr := codexFixture(t)
	a, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	b, info := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	created := rpc(t, a, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "idempotencyKey": "pending-image", "agent": record{"config": record{"provider": "codex", "cwd": ""}, "initialPrompt": "hold", "clientMessageId": "first"}}, "workspace.create.response")
	id := created["agent"].(record)["id"].(string)
	req := record{"type": "send_agent_message_request", "agentId": id, "messageId": "pending", "activeTurnBehavior": "queue", "text": "check image", "images": []record{{"mimeType": "image/png", "data": "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII="}}}
	for range 2 {
		if out := rpc(t, b, req, "send_agent_message_response"); out["deliveryStatus"] != "queued" {
			t.Fatal(out)
		}
	}
	if items := queue(t, a, id)["items"].([]any); len(items) != 1 || items[0].(record)["value"].(record)["attachments"].([]any)[0].(record)["role"] != "image" {
		t.Fatal(items)
	}
	f.ok("access", "revoke", info["currentCredentialId"].(string))
	if out := rpc(t, a, record{"type": "agent.queue.promote.request", "agentId": id, "messageId": "pending", "activeTurnBehavior": "interrupt"}, "agent.queue.promote.response"); out["promoted"] != false || out["error"] != "Invalid attachment" {
		t.Fatal(out)
	}
	if q := queue(t, a, id); q["meta"].(record)["held"] != true || len(q["items"].([]any)) != 1 {
		t.Fatal(q)
	}
	if rows := f.ok("agent", "logs", id)["entries"].([]any); len(rows) != 1 {
		t.Fatal(rows)
	}
}
