package daemon

import (
	"context"
	"testing"
	"time"
)

func TestIdleRuntimeCollection(t *testing.T) {
	a, e := openAccess(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer a.db.Close()
	if _, e = a.db.Exec(`INSERT INTO workspaces(id,cwd,project,archived,seq,descriptor) VALUES('w','test',NULL,NULL,1,'{"id":"w","status":"done","workspaceDirectory":"test"}')`); e != nil {
		t.Fatal(e)
	}
	a.startAgents(context.Background())
	defer a.stopAgents()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.clientSettings = result{}
	start := time.Now()
	makeSession := func(id string, persistent bool) context.Context {
		s := result{"id": id, "workspaceId": "w", "provider": "copilot", "status": "idle", "persistence": result{"sessionId": id}, "capabilities": result{"supportsSessionPersistence": persistent}}
		if e := a.commitAgent(s, nil, true); e != nil {
			t.Fatal(e)
		}
		ctx, cancel := context.WithCancel(a.sessions.ctx)
		a.sessions.idle[id] = &idleRuntime{agent: s, cancel: cancel, since: start}
		return ctx
	}
	ctx := makeSession("a", true)
	transient := makeSession("b", false)
	start = time.Now()
	a.collectIdle(start.Add(59 * time.Minute))
	if ctx.Err() != nil {
		t.Fatal("premature cleanup")
	}
	a.clientSettings["idleRuntimeCleanup"] = false
	a.collectIdle(start.Add(time.Hour))
	if ctx.Err() != nil {
		t.Fatal("disabled cleanup")
	}
	a.clientSettings["idleRuntimeCleanup"] = true
	a.sessions.running["c"] = &agentRun{agent: result{"labels": result{parentAgentLabel: "a"}}}
	a.collectIdle(start.Add(2 * time.Hour))
	delete(a.sessions.running, "c")
	a.collectIdle(start.Add(3 * time.Hour))
	a.collectIdle(start.Add(3*time.Hour + 59*time.Minute))
	if ctx.Err() != nil {
		t.Fatal("family protection did not reset idle hour")
	}
	a.collectIdle(start.Add(4 * time.Hour))
	s, e := a.loadAgent("a")
	if e != nil || ctx.Err() == nil || s["status"] != "closed" || object(s["persistence"])["sessionId"] != "a" {
		t.Fatal("not closed with resume handle", s, e)
	}
	if transient.Err() != nil {
		t.Fatal("nonpersistent provider lost")
	}
	a.suspendRuntimes("w")
	if transient.Err() == nil {
		t.Fatal("archived provider not stopped")
	}
}

func TestIdleCodexProbe(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply result
		allow bool
	}{
		{"empty", result{"data": []any{}, "nextCursor": nil}, true},
		{"busy", result{"data": []any{result{}}, "nextCursor": nil}, false},
		{"more", result{"data": []any{}, "nextCursor": "next"}, false},
		{"malformed", result{"data": []any{}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &codexProcess{send: make(chan result, 3), messages: make(chan codexMessage, 3)}
			c.messages <- codexMessage{ID: []byte("1"), Result: result{"data": []any{"other"}}}
			c.messages <- codexMessage{ID: []byte("2"), Result: result{"data": []any{}, "nextCursor": nil}}
			c.messages <- codexMessage{ID: []byte("3"), Result: tc.reply}
			if c.safeToCollect("root") != tc.allow || len(c.send) != 3 {
				t.Fatal("unexpected provider decision")
			}
		})
	}
}

func TestProviderDisplayEdits(t *testing.T) {
	a := &access{}
	a.sessions.instances = result{"work": result{"extends": "codex", "label": "Work"}}
	a.sessions.codexCatalogs = map[string]*modelCatalog{"work": {}}
	a.replaceInstances(result{
		"work":  result{"extends": "codex", "label": "Other", "order": float64(1), "shownModels": []any{"selected"}},
		"codex": result{"instanceSettings": result{"codexHome": result{"mode": "managed"}}},
	})
	if a.sessions.codexCatalogs["work"] == nil {
		t.Fatal("presentation or base account edit evicted the selected profile")
	}
}

func TestIdleConfigIsolation(t *testing.T) {
	a := &access{}
	a.sessions.instances = result{"shared": result{"extends": "copilot"}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.sessions.idle = map[string]*idleRuntime{"agent": {agent: result{"provider": "shared"}, cancel: cancel}}
	a.replaceInstances(result{"shared": result{"extends": "copilot"}, "pi": result{"enabled": true}})
	if ctx.Err() != nil {
		t.Fatal("unrelated settings dropped live state")
	}
	a.replaceInstances(result{"shared": result{"extends": "copilot"}, "copilot": result{"disallowedTools": []any{"write"}}})
	if ctx.Err() == nil {
		t.Fatal("base tool restriction did not invalidate session")
	}
}
