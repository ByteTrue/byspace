package daemon

import (
	"slices"
	"testing"
)

func TestLocalWorkspaceSummaryArchive(t *testing.T) {
	for _, reason := range []string{"none", "finished", "error"} {
		t.Run(reason, func(t *testing.T) {
			a, path := attentionFixture(t)
			headExec(t, a.db, `INSERT INTO workspaces VALUES('other','synthetic',NULL,NULL,2,'{"id":"other","workspaceDirectory":"synthetic","status":"attention"}');
 UPDATE directory_state SET head=2`)
			const latest = "2026-02-01T00:00:00.000Z"
			seedAttention(t, a, "active", latest, result{"lastUserMessageAt": latest})
			seedAttention(t, a, "sibling", latest, result{"workspaceId": "other", "requiresAttention": true, "attentionReason": "finished"})
			if reason != "none" {
				seedAttention(t, a, "archived", "2026-04-01", result{
					"archivedAt": "2026-04-01", "requiresAttention": true, "attentionReason": reason,
					"lastUserMessageAt": "2026-03-01T00:00:00.000Z",
				})
			}
			// Compare complete passive snapshots, including workspace links, across a cold reopen.
			unchanged := func() string {
				var raw string
				if err := a.db.QueryRow(`SELECT json_array(
      (SELECT json_group_array(json_array(id,workspace,seq,snapshot)) FROM
       (SELECT * FROM agents WHERE id!='active' ORDER BY id)),
      (SELECT json_array(seq,descriptor) FROM workspaces WHERE id='other'))`).Scan(&raw); err != nil {
					t.Fatal(err)
				}
				return raw
			}
			before := unchanged()
			check := func(stage, want string, seq int, marked bool) {
				t.Helper()
				var status, recent string
				var row, head, sync int
				var attention bool
				if err := a.db.QueryRow(`SELECT json_extract(descriptor,'$.status'),seq,head,
     json_extract(descriptor,'$.syncSeq'),json_extract(descriptor,'$.lastUserMessageAt'),
     (SELECT json_extract(snapshot,'$.requiresAttention') FROM agents WHERE id='active' AND workspace='w')
     FROM workspaces,directory_state WHERE id='w'`).Scan(&status, &row, &head, &sync, &recent, &attention); err != nil {
					t.Fatal(err)
				}
				t.Logf("%s status=%s row=%d head=%d sync=%d last=%s attention=%t", stage, status, row, head, sync, recent, attention)
				if status != want || row != seq || sync != seq || head != seq || recent != latest || attention != marked {
					t.Errorf("%s want status=%s seq=%d last=%s attention=%t", stage, want, seq, latest, marked)
				}
				if unchanged() != before {
					t.Fatal(stage, "changed archive or sibling")
				}
			}
			for _, mark := range []bool{true, false} {
				ids, err := a.changeAttention("w", mark)
				if err != nil || !slices.Equal(ids, []string{"active"}) {
					t.Fatal(ids, err)
				}
				if mark {
					check("mark", "attention", 3, true)
				} else {
					check("clear", "done", 4, false)
				}
			}
			if err := a.db.Close(); err != nil {
				t.Fatal(err)
			}
			a = reopenAttention(t, path)
			check("reopen", "done", 4, false)
			if ids, err := a.changeAttention("w", false); err != nil || len(ids) != 0 {
				t.Fatal(ids, err)
			}
			check("repeat", "done", 4, false)
		})
	}
}
