package server

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/workspace"
)

type ProjectSuggestion struct {
	RootPath       string    `json:"rootPath"`
	Name           string    `json:"name"`
	SessionCount   int       `json:"sessionCount"`
	LastActivityAt time.Time `json:"lastActivityAt"`
}

// ProjectDiscovery aggregates a single request. Only the owning goroutine merges provider results.
type ProjectDiscovery struct {
	since    time.Time
	managed  string
	allows   func(string) bool
	excluded map[string]bool
	roots    map[string]string
	groups   map[string]ProjectSuggestion
	partial  bool
}

func projectPathKey(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(path)
	}
	return path
}

func NewProjectDiscovery(now time.Time, managed string, active []string, allows func(string) bool) *ProjectDiscovery {
	q := &ProjectDiscovery{since: now.Add(-30 * 24 * time.Hour), managed: managed, allows: allows, excluded: map[string]bool{}, roots: map[string]string{}, groups: map[string]ProjectSuggestion{}}
	if resolved, err := pathutil.CanonicalPath(managed); err == nil {
		q.managed = resolved
	}
	if home, err := os.UserHomeDir(); err == nil {
		active = append(active, home)
	}
	for _, root := range active {
		if resolved, err := pathutil.CanonicalPath(root); err == nil {
			root = resolved
		}
		q.excluded[projectPathKey(root)] = true
	}
	return q
}

// Include returns a cumulative snapshot so each provider can finish independently.
func (q *ProjectDiscovery) Include(ctx context.Context, sessions []sdk.ImportableSession) []ProjectSuggestion {
	for _, session := range sessions[:min(len(sessions), importSessionSearchScanLimit)] {
		if ctx.Err() != nil {
			break
		}
		activity, err := time.Parse(time.RFC3339, session.LastActivityAt)
		if err != nil || activity.Before(q.since) || isMetadataGenerationSession(session.Title, session.FirstPromptPreview) {
			continue
		}
		root, seen := q.roots[session.Cwd]
		if !seen {
			root = q.resolve(ctx, session.Cwd)
			q.roots[session.Cwd] = root
		}
		if root == "" {
			continue
		}
		key := projectPathKey(root)
		group := q.groups[key]
		if group.SessionCount == 0 {
			group.Name = filepath.Base(root)
			group.RootPath = root
		}
		group.SessionCount++
		if activity.After(group.LastActivityAt) {
			group.LastActivityAt = activity.UTC()
		}
		q.groups[key] = group
	}
	rows := make([]ProjectSuggestion, 0, len(q.groups))
	for _, group := range q.groups {
		rows = append(rows, group)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].LastActivityAt.Equal(rows[j].LastActivityAt) {
			return rows[i].RootPath < rows[j].RootPath
		}
		return rows[i].LastActivityAt.After(rows[j].LastActivityAt)
	})
	return rows[:min(len(rows), 20)]
}

func (q *ProjectDiscovery) directory(path string) string {
	if !filepath.IsAbs(path) || q.allows != nil && !q.allows(path) {
		return ""
	}
	canonical, err := pathutil.CanonicalPath(path)
	if err != nil {
		q.partial = q.partial || !os.IsNotExist(err)
		return ""
	}
	if q.allows != nil && !q.allows(canonical) {
		return ""
	}
	info, err := os.Stat(canonical)
	if err != nil || !info.IsDir() {
		return ""
	}
	return canonical
}

func (q *ProjectDiscovery) resolve(ctx context.Context, path string) string {
	cwd := q.directory(path)
	if cwd == "" || filepath.Dir(cwd) == cwd {
		return ""
	}
	root := workspace.WorktreeMainRepoRoot(ctx, cwd)
	if root == "" {
		root = prunedMainRoot(cwd)
		if root == "" {
			if pathutil.IsWithin(q.managed, cwd) {
				return ""
			}
			root = cwd
		}
	}
	root = q.directory(root)
	if root == "" || filepath.Dir(root) == root || q.excluded[projectPathKey(root)] {
		return ""
	}
	return root
}

// Git stops recognizing a linked checkout after its administrative directory is
// pruned. Recover only a regular pointer to an existing main repository.
func prunedMainRoot(cwd string) string {
	for dir := cwd; filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
		path := filepath.Join(dir, ".git")
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
			return ""
		}
		file, err := os.Open(path)
		if err != nil {
			return ""
		}
		data, err := io.ReadAll(io.LimitReader(file, 8192))
		file.Close()
		pointer, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
		if err != nil || !ok {
			return ""
		}
		target := filepath.FromSlash(strings.TrimSpace(pointer))
		if !filepath.IsAbs(target) {
			target = filepath.Join(dir, target)
		}
		links := filepath.Dir(target)
		gitDir := filepath.Dir(links)
		if filepath.Base(links) != "worktrees" || filepath.Base(gitDir) != ".git" {
			return ""
		}
		if stat, err := os.Stat(gitDir); err == nil && stat.IsDir() {
			return filepath.Dir(gitDir)
		}
		return ""
	}
	return ""
}
