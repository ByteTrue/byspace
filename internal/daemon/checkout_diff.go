package daemon

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// Keep metadata when patch generation reaches its per-snapshot ceiling.
	reviewTrackedPatchLimit = 320
	reviewFileLimit         = 1024
	reviewPatchLimit        = 1 << 20
)

type diffSnapshot struct {
	Base, Head, Merge string
	Files             []result
	Error             result
	Large             bool
}

func (d diffSnapshot) payload() result {
	return result{"files": d.Files, "diffTooLarge": d.Large, "error": d.Error}
}
func reviewDiff(r checkoutRequest, err error) diffSnapshot {
	d := diffSnapshot{Files: []result{}}
	fail := func(code, msg string) diffSnapshot { d.Error = checkoutError(code, msg); return d }
	if err != nil {
		return fail("NOT_GIT_REPO", "Workspace unavailable")
	}
	dir, err := repository(r.Cwd)
	if err != nil {
		return fail("NOT_GIT_REPO", "Git checkout required")
	}
	if r.Compare.Mode != "" {
		r.Base.Kind, r.Base.Rev, r.Head.Kind = "rev", "HEAD", "worktree"
		if r.Compare.Mode == "base" || r.Compare.Mode == "all" {
			r.Base.Rev = r.Compare.BaseRef
			r.MergeBase = true
			if r.Compare.Mode == "base" {
				r.Head.Kind, r.Head.Rev = "rev", "HEAD"
			}
		} else if r.Compare.Mode != "uncommitted" {
			return fail("INVALID_COMPARE", "Unknown comparison mode")
		}
		r.IgnoreWhitespace = r.Compare.IgnoreWhitespace
	}
	resolve := func(rev string) string {
		if rev == "" || strings.ContainsAny(rev, "\x00:") {
			return ""
		}
		return gitValue(dir, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	}
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all", "--no-color", "--find-renames", "--no-relative", "--no-prefix", "--no-indent-heuristic"}
	if r.IgnoreWhitespace {
		args = append(args, "-w")
	}
	switch r.Base.Kind {
	case "rev":
		d.Base = resolve(r.Base.Rev)
		if d.Base == "" && r.Base.Rev == "HEAD" && gitValue(dir, "symbolic-ref", "--quiet", "HEAD") != "" {
			r.Base.Kind = "empty"
		} else if d.Base == "" {
			return fail("REF_NOT_FOUND", "Base revision not found")
		}
	case "empty", "index":
	default:
		return fail("INVALID_COMPARE", "Invalid base")
	}
	if r.Base.Kind == "empty" {
		d.Base = gitValue(dir, "hash-object", "-t", "tree", "--stdin")
	}
	switch r.Head.Kind {
	case "rev":
		d.Head = resolve(r.Head.Rev)
		if d.Head == "" {
			return fail("REF_NOT_FOUND", "Head revision not found")
		}
	case "index":
		args = append(args, "--cached")
	case "worktree":
	default:
		return fail("INVALID_COMPARE", "Invalid head")
	}
	if r.Base.Kind == "index" && r.Head.Kind != "worktree" {
		return fail("INVALID_COMPARE", "Index requires worktree")
	}
	base := d.Base
	if r.MergeBase {
		head := d.Head
		if head == "" {
			head = "HEAD"
		}
		d.Merge = gitValue(dir, "merge-base", base, head)
		if d.Merge == "" {
			return fail("REF_NOT_FOUND", "No common ancestor")
		}
		base = d.Merge
	}
	if base != "" {
		args = append(args, base)
	}
	if d.Head != "" {
		args = append(args, d.Head)
	}
	rel, _ := filepath.Rel(dir, r.Cwd)
	paths := []string{"--", ":(literal)" + filepath.ToSlash(rel)}
	changes, e := localGit(dir, "", append(append(args, "--name-status", "-z"), paths...)...)
	if e != nil {
		return fail("UNKNOWN", "Cannot compare revisions")
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return fail("UNKNOWN", "Cannot open checkout")
	}
	defer root.Close()
	fields := strings.Split(changes, "\x00")
	budget := 2 << 20
	overflow := func() diffSnapshot {
		d.Files = []result{}
		d.Large = true
		return fail("UNKNOWN", "More than 1024 changed files. Narrow the comparison.")
	}
	deleted := map[string]int{}
	for len(fields) > 1 {
		kind, name := fields[0], fields[1]
		fields = fields[2:]
		old := ""
		if strings.HasPrefix(kind, "R") && len(fields) > 0 {
			old, name = name, fields[0]
			fields = fields[1:]
		}
		if r.Type == "checkout.commits.file_diff.request" && name != r.Path {
			continue
		}
		if privateFile.MatchString(name) || privateFile.MatchString(old) || !utf8.ValidString(name) {
			continue
		}
		if r.Head.Kind == "worktree" && kind != "D" {
			if _, e := safeEntry(root, name); e != nil {
				continue
			}
			file, e := openRegular(root, name)
			if e != nil {
				continue
			}
			file.Close()
		}
		file := newDiffFile(name, kind)
		if old != "" {
			file["oldPath"] = old
		}
		if len(d.Files) >= reviewFileLimit {
			return overflow()
		}
		if kind == "D" {
			deleted[name] = len(d.Files)
		}
		if budget <= 0 || len(d.Files) >= reviewTrackedPatchLimit {
			file["status"] = "too_large"
			d.Large = true
			d.Files = append(d.Files, file)
			continue
		}
		selectPaths := []string{"--", ":(literal)" + name}
		if old != "" {
			selectPaths = append(selectPaths, ":(literal)"+old)
		}
		patch, err := localGit(dir, "", append(append(args, "--patch", "--unified=3"), selectPaths...)...)
		if err != nil {
			return fail("UNKNOWN", "Cannot read patch")
		}
		budget -= min(len(patch), reviewPatchLimit)
		if len(patch) > reviewPatchLimit || strings.Count(patch, "\n") > 20000 || budget < 0 {
			file["status"] = "too_large"
			d.Large = true
		} else if strings.Contains(patch, "\nBinary files ") || !utf8.ValidString(patch) {
			file["status"] = "binary"
		} else {
			parsePatch(file, patch)
			if r.IgnoreWhitespace && kind == "M" && patch == "" {
				continue
			}
		}
		d.Files = append(d.Files, file)
	}
	if r.Head.Kind == "worktree" && r.Base.Kind != "index" {
		names, e := localGit(dir, "", append([]string{"ls-files", "--others", "--exclude-standard", "-z"}, paths...)...)
		if e != nil {
			return fail("UNKNOWN", "Cannot list new files")
		}

		for name := range strings.SplitSeq(names, "\x00") {
			if name == "" || !utf8.ValidString(name) {
				continue
			}

			st, e := safeEntry(root, name)
			if e != nil || !st.Mode().IsRegular() {
				continue
			}
			f, e := openRegular(root, name)
			if e == outsideWorkspace {
				continue
			}
			if e != nil {
				return fail("UNKNOWN", "Changed file unavailable. Refresh the comparison.")
			}
			st, e = f.Stat()
			if e != nil {
				f.Close()
				return fail("UNKNOWN", "Cannot inspect changed file")
			}
			index, reappeared := deleted[name]
			if !reappeared && len(d.Files) >= reviewFileLimit {
				f.Close()
				return overflow()
			}
			file := newDiffFile(name, "A")
			if reappeared {
				file = d.Files[index]
				file["isDeleted"] = false
			} else {
				d.Files = append(d.Files, file)
			}
			if reappeared && file["status"] != "ok" {
				f.Close()
				continue
			}
			if budget <= 0 || st.Size() > reviewPatchLimit {
				f.Close()
				file["status"] = "too_large"
				d.Large = true
				continue
			}
			data, e := io.ReadAll(io.LimitReader(f, reviewPatchLimit+1))
			f.Close()
			if e != nil {
				return fail("UNKNOWN", "Cannot read changed file")
			}
			budget -= len(data)
			if len(data) > reviewPatchLimit || strings.Count(string(data), "\n") > 20000 || budget < 0 {
				file["status"] = "too_large"
				d.Large = true
			} else if binaryText(data) {
				file["status"] = "binary"
			} else if len(data) > 0 {
				lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
				if reappeared && len(file["hunks"].([]result)) != 0 {
					replacementPatch(file, lines)
					continue
				}
				parsePatch(file, "@@ -0,0 +1,"+strconv.Itoa(len(lines))+" @@\n+"+strings.Join(lines, "\n+"))
			}
		}
	}
	return d
}
func newDiffFile(name, kind string) result {
	return result{"path": name, "isNew": kind == "A", "isDeleted": kind == "D", "additions": 0, "deletions": 0, "hunks": []result{}, "status": "ok"}
}

var hunkPattern = regexp.MustCompile("^@@ -([0-9]+)(?:,([0-9]+))? \\+([0-9]+)(?:,([0-9]+))? @@")

func parsePatch(file result, patch string) {
	hunks := []result{}
	var h result
	for line := range strings.SplitSeq(patch, "\n") {
		if line == "" {
			continue
		}
		if m := hunkPattern.FindStringSubmatch(line); m != nil {
			n := func(i int) int {
				if m[i] == "" {
					return 1
				}
				v, _ := strconv.Atoi(m[i])
				return v
			}
			h = result{"oldStart": n(1), "oldCount": n(2), "newStart": n(3), "newCount": n(4), "lines": []result{{"type": "header", "content": m[0]}}}
			hunks = append(hunks, h)
			continue
		}
		if h == nil {
			continue
		}
		kind := "context"
		switch line[0] {
		case '+':
			kind = "add"
			file["additions"] = file["additions"].(int) + 1
		case '-':
			kind = "remove"
			file["deletions"] = file["deletions"].(int) + 1
		case ' ':
		default:
			continue
		}
		h["lines"] = append(h["lines"].([]result), result{"type": kind, "content": strings.TrimSuffix(line[1:], "\r")})
	}
	file["hunks"] = hunks
}

// Git reports a staged deletion and its replacement separately. Keep one row,
// and trim shared edges without copying either version to a temporary file.
func replacementPatch(file result, lines []string) {
	hunks := file["hunks"].([]result)
	if len(hunks) == 0 {
		return
	}
	before := hunks[0]["lines"].([]result)[1:]
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	start := 0
	for start < len(before) && start < len(lines) && before[start]["content"] == lines[start] {
		start++
	}
	oldEnd, newEnd := len(before), len(lines)
	for oldEnd > start && newEnd > start && before[oldEnd-1]["content"] == lines[newEnd-1] {
		oldEnd--
		newEnd--
	}
	file["deletions"], file["additions"] = oldEnd-start, newEnd-start
	if start == oldEnd && start == newEnd {
		file["hunks"] = []result{}
		return
	}
	h := hunks[0]
	h["newStart"] = 1
	h["newCount"] = len(lines)
	body := []result{{"type": "header", "content": "@@ -1," + strconv.Itoa(len(before)) + " +1," + strconv.Itoa(len(lines)) + " @@"}}
	for _, line := range lines[:start] {
		body = append(body, result{"type": "context", "content": line})
	}
	body = append(body, before[start:oldEnd]...)
	for _, line := range lines[start:newEnd] {
		body = append(body, result{"type": "add", "content": line})
	}
	for _, line := range lines[newEnd:] {
		body = append(body, result{"type": "context", "content": line})
	}
	h["lines"] = body
}
