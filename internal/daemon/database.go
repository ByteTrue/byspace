package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"
)

func openAccess(home string) (*access, error) {
	a := &access{home: home}
	if err := a.openDatabase(); err != nil {
		if a.db != nil {
			a.db.Close()
		}
		return nil, fmt.Errorf("DATABASE_OPEN: %w", err)
	}
	return a, nil
}

func secureDatabase(path string) error {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		p := path + suffix
		info, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("invalid database file")
		}
		if err = os.Chmod(p, 0600); err != nil {
			return err
		}
	}
	return nil
}

func (a *access) openDatabase() error {
	path := filepath.Join(a.home, "byspace.db")
	if err := secureDatabase(path); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	a.db, err = sql.Open("sqlite3", path)
	if err != nil {
		return err
	}
	a.db.SetMaxOpenConns(1)
	var version int
	if err = a.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > 0 {
		var minReader int
		if err = a.db.QueryRow("SELECT max(min_reader_version) FROM schema_versions").Scan(&minReader); err != nil {
			if version > 1 {
				return errors.New("DATABASE_SCHEMA_TOO_NEW")
			}
			return err
		}
		if minReader > 1 {
			return errors.New("DATABASE_SCHEMA_TOO_NEW")
		}
	}
	if _, err = a.db.Exec("PRAGMA foreign_keys=ON; PRAGMA busy_timeout=3000; PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL; PRAGMA wal_autocheckpoint=0"); err != nil {
		return err
	}
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	legacy := filepath.Join(a.home, "access.json")
	var raw []byte
	if version == 0 {
		var n int
		if err = tx.QueryRow("SELECT count(*) FROM sqlite_schema").Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			return errors.New("unrecognized database")
		}
		info, e := os.Lstat(legacy)
		if errors.Is(e, os.ErrNotExist) {
			if _, e = os.Stat(filepath.Join(a.home, "daemon-key")); !errors.Is(e, os.ErrNotExist) {
				return errors.New("missing access store")
			}
			raw, err = json.Marshal(accessData{Version: 1, Accounts: []account{{ID: "owner", Label: "Owner", Permissions: Preset("owner"), CreatedAt: time.Now().UTC()}}})
		} else if e != nil || !info.Mode().IsRegular() {
			return errors.New("invalid access file")
		} else {
			raw, err = os.ReadFile(legacy)
		}
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`CREATE TABLE schema_versions(min_reader_version INTEGER NOT NULL);
 INSERT INTO schema_versions VALUES(1);
 CREATE TABLE authorization(id INTEGER PRIMARY KEY CHECK(id=1), snapshot BLOB NOT NULL);
 CREATE TABLE projects(id TEXT PRIMARY KEY, root TEXT NOT NULL UNIQUE, seq INTEGER NOT NULL UNIQUE, descriptor TEXT NOT NULL CHECK(json_valid(descriptor)));
 CREATE TABLE workspaces(id TEXT PRIMARY KEY, cwd TEXT NOT NULL, project TEXT REFERENCES projects(id), archived TEXT, seq INTEGER NOT NULL, descriptor TEXT NOT NULL CHECK(json_valid(descriptor)));
 CREATE INDEX workspace_directory ON workspaces(archived,seq);
 CREATE INDEX workspace_archive ON workspaces(archived DESC,id);
 CREATE INDEX workspace_project ON workspaces(project,archived);
 CREATE TABLE workspace_labels(key TEXT PRIMARY KEY,name TEXT NOT NULL,color TEXT NOT NULL);
 CREATE TABLE directory_state(generation TEXT NOT NULL, head INTEGER NOT NULL, project_head INTEGER NOT NULL, label_head INTEGER NOT NULL);
 INSERT INTO directory_state VALUES(lower(hex(randomblob(16))),0,0,0);
 PRAGMA user_version=1`); err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO authorization VALUES(1,?)", raw); err != nil {
			return err
		}
	} else if err = tx.QueryRow("SELECT snapshot FROM authorization WHERE id=1").Scan(&raw); err != nil {
		return err
	}
	if json.Unmarshal(raw, &a.data) != nil || a.data.Version != 1 || len(a.data.Accounts) == 0 || a.data.Accounts[0].ID != "owner" {
		return errors.New("invalid access data; refusing to reset authorizations")
	}
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS project_removals(id TEXT PRIMARY KEY,seq INTEGER UNIQUE NOT NULL);
 CREATE TABLE IF NOT EXISTS workspace_lifecycle(workspace TEXT REFERENCES workspaces(id),phase TEXT,state TEXT NOT NULL,PRIMARY KEY(workspace,phase));
 UPDATE workspace_lifecycle SET state=json_set(state,'$.status','failed','$.error','Interrupted by restart') WHERE json_extract(state,'$.status')='running'`); err != nil {
		return err
	}
	if _, err = tx.Exec(agentSchema + uploadSchema + scheduleSchema + pushSchema + catalogSchema + profileSecretSchema); err != nil {
		return err
	}
	if _, err = tx.Exec("CREATE TABLE IF NOT EXISTS managed_trees(path TEXT PRIMARY KEY, source TEXT NOT NULL, stamp TEXT NOT NULL, branch TEXT NOT NULL, head TEXT NOT NULL)"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err = secureDatabase(path); err != nil {
		return err
	}
	// Older BySpace builds must fail closed instead of opening an obsolete
	// credential snapshot. A crash before rename resumes from SQLite.
	const marker = "{\"Version\":2}\n"
	if info, e := os.Lstat(legacy); e == nil {
		if !info.Mode().IsRegular() {
			return errors.New("invalid access file")
		}
		if b, e := os.ReadFile(legacy); e == nil && string(b) == marker {
			return nil
		}
	}
	tmp, err := os.CreateTemp(a.home, ".access-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.WriteString(marker); err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), legacy)
}

func (a *access) save(next accessData) error {
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	res, err := a.db.Exec("UPDATE authorization SET snapshot=? WHERE id=1", raw)
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return errors.New("authorization record missing")
	}
	a.data = next
	a.revision++
	return nil
}

func (a *access) checkpoint(stop <-chan struct{}) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			a.db.Exec("PRAGMA wal_checkpoint(PASSIVE)")
		}
	}
}
