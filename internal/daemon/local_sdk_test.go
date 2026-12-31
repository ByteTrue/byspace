package daemon

import (
	"encoding/json"
	"testing"
)

func TestLocalSDKMetadata(t *testing.T) {
	a := ordinaryStore(t)
	a.data.Accounts = []account{{ID: "owner", Permissions: []string{"workspace.read", "workspace.manage"}}}
	p := &peer{private: true, account: "owner", queue: make(chan outbound, 2)}
	if !localWorkspaceMetadataUpdate(p, a.caller(p)) {
		t.Fatal("update not advertised")
	}
	for _, other := range []*peer{{account: "owner"}, {private: true, account: "owner", ceiling: []string{"workspace.read"}}, {private: true, account: "owner", ceiling: []string{"workspace.manage"}}} {
		if localWorkspaceMetadataUpdate(other, a.caller(other)) {
			t.Fatal("overstated support")
		}
	}
	for _, id := range []string{"w", "missing"} {
		raw, e := json.Marshal(result{"type": "workspace.metadata.update.request", "requestId": "local", "workspaceId": id, "patch": result{"title": "example"}})
		if e != nil || !a.directoryFrame(p, raw) || len(p.queue) != 1 {
			t.Fatal("expected one response", e)
		}
		msg := (<-p.queue).frame["message"].(result)
		payload := msg["payload"].(result)
		if msg["type"] != "workspace.metadata.update.response" || payload["workspaceId"] != id || payload["requestId"] != "local" || payload["accepted"] != (id == "w") {
			t.Fatal(msg)
		}
		if id == "missing" && (payload["metadata"] != nil || payload["error"] != "Workspace not found") {
			t.Fatal(payload)
		}
		b, _ := json.Marshal(msg)
		t.Log("WIRE", string(b))
	}
	var title string
	if e := a.db.QueryRow("SELECT json_extract(descriptor,'$.metadata.title') FROM workspaces WHERE id='w'").Scan(&title); e != nil || title != "example" {
		t.Fatal(title, e)
	}
}
