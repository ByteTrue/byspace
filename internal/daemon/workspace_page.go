package daemon

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

type workspaceSort struct {
	Key       string `json:"key"`
	Direction string `json:"direction"`
}

func (s workspaceSort) usesCollation() bool {
	return s.Key == "name" || s.Key == "project_id"
}

// Match only descriptor values. Never use the query to open paths or read file content.
func workspaceMatchClass(w result, query string) int {
	lower := cases.Lower(language.Und).String
	tokens := strings.Fields(lower(query))
	if len(tokens) == 0 {
		return historyWord
	}
	fields := []string{}
	for _, k := range []string{"name", "title", "branch", "projectDisplayName", "projectId", "workspaceDirectory", "id"} {
		fields = append(fields, str(w[k]))
	}
	switch labels := w["labels"].(type) {
	case []string:
		fields = append(fields, labels...)
	case []any:
		for _, v := range labels {
			fields = append(fields, str(v))
		}
	}
	if w["metadata"] != nil {
		raw, ok := w["metadata"].(json.RawMessage)
		if !ok {
			raw, _ = json.Marshal(w["metadata"])
		}
		fields = append(fields, metadataSearchFields(raw)...)
	}
	// Workspace search allows subsequences, but not spelling corrections.
	return textFieldsClass(tokens, fields, lower, false)
}

type directoryPageKey struct {
	ID       string          `json:"id"`
	Mode     string          `json:"mode,omitempty"`
	HasQuery bool            `json:"hasQuery"`
	Rank     *int            `json:"matchClassRank"`
	Recency  int64           `json:"recencyMs"`
	Sort     []workspaceSort `json:"sort,omitempty"`
	Values   result          `json:"values,omitempty"`
}

func workspaceKey(w result, r directoryRequest) directoryPageKey {
	k := directoryPageKey{ID: str(w["id"]), Sort: r.Sort}
	for _, key := range []string{"lastUserMessageAt", "createdAt", "updatedAt"} {
		if t, e := time.Parse(time.RFC3339Nano, str(w[key])); e == nil {
			k.Recency = max(k.Recency, t.UnixMilli())
		}
	}
	if len(r.Sort) == 0 {
		k.Mode = "workspace_discovery"
		k.HasQuery = strings.TrimSpace(r.Filter.Query) != ""
		if k.HasQuery {
			rank := workspaceMatchClass(w, r.Filter.Query)
			k.Rank = &rank
		}
		return k
	}
	k.Values = result{}
	for _, s := range r.Sort {
		switch s.Key {
		case "name":
			// Full lowercase keeps dotted I and contextual final sigma in page keys.
			k.Values[s.Key] = cases.Lower(language.Und).String(str(w["name"]))
		case "project_id":
			k.Values[s.Key] = strings.ToLower(str(w["projectId"]))
		case "activity_at":
			k.Values[s.Key] = float64(k.Recency)
		case "status_priority":
			status := map[string]int{"needs_input": 0, "failed": 1, "running": 2, "waiting": 3, "attention": 4, "done": 5}
			priority, ok := status[str(w["status"])]
			if !ok {
				priority = 5
			}
			k.Values[s.Key] = float64(priority)
		}
	}
	return k
}

func (k directoryPageKey) compare(other directoryPageKey, names *collate.Collator) int {
	if len(k.Sort) == 0 {
		if k.Rank != nil && other.Rank != nil && *k.Rank != *other.Rank {
			return cmp.Compare(*k.Rank, *other.Rank)
		}
		if k.Recency != other.Recency {
			return cmp.Compare(other.Recency, k.Recency)
		}
	}
	for _, s := range k.Sort {
		a, b := k.Values[s.Key], other.Values[s.Key]
		n := strings.Compare(str(a), str(b))
		if s.usesCollation() {
			n = names.CompareString(str(a), str(b))
		}
		if av, ok := a.(float64); ok {
			bv, _ := b.(float64)
			n = cmp.Compare(av, bv)
		}
		if n != 0 {
			if s.Direction == "desc" {
				return -n
			}
			return n
		}
	}
	return strings.Compare(k.ID, other.ID)
}

func workspacePage(r directoryRequest, entries, empty []result) (result, error) {
	for _, s := range r.Sort {
		if !slices.Contains([]string{"name", "activity_at", "project_id", "status_priority"}, s.Key) {
			return nil, errors.New("invalid_sort: Invalid workspace sort")
		}
	}
	out, err := directoryPage(entries, r.Sort, strings.TrimSpace(r.Filter.Query) != "", r.Page.Limit, r.Page.Cursor, func(row result) directoryPageKey { return workspaceKey(row, r) })
	if err == nil {
		out["emptyProjects"] = empty
	}
	return out, err
}

// Snapshot status ordering uses only the already projected fields.
func snapshotPriority(a result) float64 {
	if len(array(a["pendingPermissions"])) > 0 || a["attentionReason"] == "permission" {
		return 0
	}
	if a["requiresAttention"] == true && a["attentionReason"] == "error" {
		return 1
	}
	waiting := a["waitingOn"]
	if waiting == nil {
		work := object(a["backgroundWork"])
		waiting = work["runningCount"]
		if waiting == nil {
			waiting = work["count"]
		}
	}
	if a["status"] == "running" || waitingCount(waiting) > 0 {
		return 2
	}
	if a["status"] == "initializing" {
		return 3
	}
	return 4
}

// History receives already filtered local rows. The ordering never changes
// the caller's visibility or looks up additional rows.
func passiveHistoryPage(r agentRead, entries []result) (result, error) {
	order := []workspaceSort{}
	for _, s := range r.Sort {
		order = append(order, workspaceSort{s.Key, s.Direction})
	}
	if len(order) == 0 {
		order = append(order, workspaceSort{"updated_at", "desc"})
	}
	return directoryPage(entries, order, false, r.Page.Limit, r.Page.Cursor, func(row result) directoryPageKey {
		a := object(row["agent"])
		key := directoryPageKey{ID: str(a["id"]), Sort: order, Values: result{}}
		for _, s := range order {
			fields := map[string][]string{"created_at": {"createdAt"}, "updated_at": {"updatedAt", "lastActivityAt"}, "archived_at": {"archivedAt"}}
			if s.Key == "status_priority" {
				key.Values[s.Key] = snapshotPriority(a)
				continue
			}
			if s.Key == "title" {
				key.Values[s.Key] = strings.Map(func(r rune) rune {
					if r >= 'A' && r <= 'Z' {
						return r + 'a' - 'A'
					}
					return r
				}, str(a["title"]))
				continue
			}
			var value int64
			for _, name := range fields[s.Key] {
				if t, e := time.Parse(time.RFC3339Nano, str(a[name])); e == nil {
					value = max(value, t.UnixMilli())
				}
			}
			key.Values[s.Key] = float64(value)
		}
		return key
	})
}

var errDirectoryCursor = errors.New("invalid_cursor: Invalid directory cursor for this sort")

func directoryPage(entries []result, sort []workspaceSort, hasQuery bool, limit int, token string, makeKey func(result) directoryPageKey) (result, error) {
	if limit == 0 {
		limit = 200
	}
	if limit < 1 || limit > 200 {
		return nil, errors.New("invalid_limit: Invalid directory page size")
	}
	for _, s := range sort {
		if s.Direction != "asc" && s.Direction != "desc" {
			return nil, errors.New("invalid_sort: Invalid directory sort")
		}
	}
	var cursor directoryPageKey
	if token != "" {
		raw, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || json.Unmarshal(raw, &cursor) != nil || cursor.ID == "" || !slices.Equal(cursor.Sort, sort) ||
			(len(sort) == 0 && (cursor.Mode != "workspace_discovery" || cursor.HasQuery != hasQuery || cursor.HasQuery != (cursor.Rank != nil))) ||
			(len(sort) > 0 && (cursor.Mode != "" || cursor.Values == nil)) {
			return nil, errDirectoryCursor
		}
	}
	type ranked struct {
		row result
		key directoryPageKey
	}
	rows := make([]ranked, 0, len(entries))
	for _, w := range entries {
		rows = append(rows, ranked{w, makeKey(w)})
	}
	// Match the reference Windows Node en-US locale for workspace names and project IDs.
	var names *collate.Collator
	for _, s := range sort {
		if s.usesCollation() {
			names = collate.New(language.AmericanEnglish)
			break
		}
	}
	slices.SortFunc(rows, func(a, b ranked) int { return a.key.compare(b.key, names) })
	total := len(rows)
	if token != "" {
		for len(rows) > 0 && rows[0].key.compare(cursor, names) <= 0 {
			rows = rows[1:]
		}
	}
	entries = entries[:0]
	for _, v := range rows[:min(limit, len(rows))] {
		entries = append(entries, v.row)
	}
	page := result{"totalCount": total, "prevCursor": nullable(token), "nextCursor": nil, "hasMore": len(rows) > limit}
	if len(rows) > limit {
		raw, err := json.Marshal(rows[limit-1].key)
		if err != nil {
			return nil, err
		}
		page["nextCursor"] = base64.RawURLEncoding.EncodeToString(raw)
	}
	return result{"entries": entries, "pageInfo": page}, nil
}
