package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLocalProjectListRegistrationOrder(t *testing.T) {
	d := localDirectoryFixture(t)
	d.projectHead = 3
	if _, err := d.Exec("CREATE TABLE project_removals(id TEXT,seq INTEGER)"); err != nil {
		t.Fatal(err)
	}
	check := func(cli bool, sync string, want string) {
		t.Helper()
		r := directoryRequest{Type: "project.list.request", listRows: cli}
		if sync != "" {
			if err := json.Unmarshal([]byte(sync), &r); err != nil {
				t.Fatal(err)
			}
		}
		out, err := d.run(r)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, raw := range out["projects"].([]json.RawMessage) {
			var item result
			if err = json.Unmarshal(raw, &item); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, item["projectId"].(string))
		}
		if strings.Join(ids, ",") != want {
			t.Errorf("cli=%t sync=%s got %v want %s", cli, sync, ids, want)
		}
	}
	check(true, "", "p,q,r")
	if out := localRead(t, d, `{"type":"project.rename.request","projectId":"p","customName":"Zed"}`); out["accepted"] != true {
		t.Fatal(out)
	}
	check(true, "", "p,q,r")
	check(false, "", "q,r,p")
	check(true, `{"sync":{"generation":"gen","afterSeq":1}}`, "q,r,p")
	check(false, `{"sync":{"generation":"gen","afterSeq":3}}`, "p")
}
