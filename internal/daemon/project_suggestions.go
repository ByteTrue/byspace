package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Only use the project roots and activity metadata already stored by this desktop.
// A removed project's archived workspaces retain its main root, including worktrees.
// Do not open provider history, launch tools, or inspect conversation content.
func (a *access) localProjectSuggestions(r directoryRequest, now time.Time) (result, error) {
	since := now.Add(-30 * 24 * time.Hour)
	if r.Since != "" {
		var err error
		since, err = time.Parse(time.RFC3339Nano, r.Since)
		if err != nil {
			return nil, errors.New("invalid_since: Invalid timestamp")
		}
	}
	if r.Limit == 0 {
		r.Limit = 20
	}
	if r.Limit < 1 || r.Limit > 100 {
		return nil, errors.New("invalid_limit: Invalid suggestion limit")
	}
	key := func(s string) string {
		s = filepath.Clean(s)
		if runtime.GOOS == "windows" {
			return strings.ToLower(s)
		}
		return s
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	excluded := map[string]bool{key(home): true, key(a.home): true}
	active, err := a.db.Query("SELECT root FROM projects")
	if err != nil {
		return nil, err
	}
	defer active.Close()
	for active.Next() {
		var root string
		if err := active.Scan(&root); err != nil {
			return nil, err
		}
		excluded[key(root)] = true
	}
	if err := active.Err(); err != nil {
		return nil, err
	}
	query := `SELECT json_extract(w.descriptor,'$.projectRootPath'),
 json_extract(a.snapshot,'$.provider'),
 coalesce(json_extract(a.snapshot,'$.lastUserMessageAt'),json_extract(a.snapshot,'$.createdAt')) AS activity
 FROM workspaces w JOIN agents a ON a.workspace=w.id
 WHERE w.project IS NULL AND w.archived IS NOT NULL
 AND json_extract(w.descriptor,'$.projectRootPath') IS NOT NULL
 AND NOT coalesce(json_extract(w.descriptor,'$.background'),0)
 AND NOT coalesce(json_extract(a.snapshot,'$.internal'),0)
 AND NOT coalesce(json_extract(a.snapshot,'$.background'),0)
 AND json_extract(a.snapshot,'$.provider') IS NOT NULL
 AND activity IS NOT NULL`
	var args []any
	// Setup asks separately for each enabled provider. Bound the common case in SQL.
	if len(r.Providers) == 1 {
		query += " AND json_extract(a.snapshot,'$.provider')=?"
		args = append(args, r.Providers[0])
	}
	query += " ORDER BY activity DESC,a.seq DESC"
	if len(r.Providers) == 1 {
		query += " LIMIT 500"
	}
	rows, err := a.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type group struct {
		root      string
		last      time.Time
		count     int
		providers []string
	}
	groups := map[string]*group{}
	var ordered []*group
	scanned := map[string]int{}
	for rows.Next() {
		var root, provider, stamp string
		if err := rows.Scan(&root, &provider, &stamp); err != nil {
			return nil, err
		}
		if provider == "" || r.Providers != nil && !slices.Contains(r.Providers, provider) {
			continue
		}
		scanned[provider]++
		if scanned[provider] > 500 {
			continue
		}
		at, e := time.Parse(time.RFC3339Nano, stamp)
		if e != nil || at.Before(since) {
			continue
		}
		root = filepath.Clean(root)
		id := key(root)
		if excluded[id] || !filepath.IsAbs(root) || root == filepath.Dir(root) || strings.HasPrefix(filepath.ToSlash(root), "//") {
			continue
		}
		g := groups[id]
		if g == nil {
			if !isDir(root) {
				excluded[id] = true
				continue
			}
			g = &group{root: root, last: at}
			groups[id] = g
			ordered = append(ordered, g)
		}
		if at.After(g.last) {
			g.last = at
		}
		g.count++
		if !slices.Contains(g.providers, provider) {
			g.providers = append(g.providers, provider)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(ordered, func(x, y *group) int { return y.last.Compare(x.last) })
	items := []result{}
	for _, g := range ordered[:min(len(ordered), r.Limit)] {
		slices.Sort(g.providers)
		items = append(items, result{"rootPath": g.root, "displayName": filepath.Base(g.root), "sessionCount": g.count, "providerIds": g.providers, "lastActivityAt": g.last.UTC().Format("2006-01-02T15:04:05.000Z")})
	}
	return result{"suggestions": items, "providerErrors": []result{}}, nil
}
