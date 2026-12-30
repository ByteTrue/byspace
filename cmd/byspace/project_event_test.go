package main_test

import "testing"

func TestProjectEventsBelongToObserver(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	watcher, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	sub := rpc(t, watcher, record{"type": "session.events.set_subscription.request", "events": []string{"project.update"}}, "session.events.set_subscription.response")
	observe := func() record {
		t.Helper()
		msg := receive(t, watcher)["message"].(record)
		p := msg["payload"].(record)
		if msg["type"] != "project.update" || p["subscriptionId"] != sub["subscriptionId"] {
			t.Fatal(msg)
		}
		return p["project"].(record)
	}
	root := t.TempDir()
	project := rpc(t, c, record{"type": "project.add.request", "cwd": root}, "project.add.response")["project"].(record)
	if observe()["projectId"] != project["projectId"] {
		t.Fatal("wrong project")
	}
	for _, name := range []string{"First", "Next"} {
		rpc(t, c, record{"type": "project.rename.request", "projectId": project["projectId"], "customName": name}, "project.rename.response")
		if observe()["projectDisplayName"] != name {
			t.Fatal("name not updated")
		}
		if name == "First" {
			rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")
		}
	}
}
