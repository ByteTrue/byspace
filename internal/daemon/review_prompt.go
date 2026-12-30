package daemon

import (
	"fmt"
	"io/fs"
	"reflect"
	"strings"
)

func positiveLine(v any) bool { n, ok := v.(float64); return ok && n > 0 && n == float64(int(n)) }
func reviewText(v result) string {
	if v["role"] != nil || v["contextKind"] != nil {
		return ""
	}
	mime := map[string]string{"review": "application/paseo-review", "forge_change_request": "application/paseo-forge-change-request", "forge_issue": "application/paseo-forge-issue", "github_issue": "application/github-issue", "github_pr": "application/github-pr"}[str(v["type"])]
	if mime == "" || v["mimeType"] != mime {
		return ""
	}
	var b strings.Builder
	if v["type"] != "review" {
		if !positiveLine(v["number"]) || str(v["url"]) == "" {
			return ""
		}
		brand := str(v["forge"])
		if brand == "" || strings.HasPrefix(str(v["type"]), "github_") {
			brand = "github"
		}
		label := map[string]string{"github": "GitHub", "gitlab": "GitLab", "gitea": "Gitea", "forgejo": "Forgejo", "codeberg": "Codeberg"}[brand]
		if label == "" {
			label = brand
		}
		kind := "PR #"
		issue := strings.HasSuffix(str(v["type"]), "_issue")
		if issue {
			kind = "Issue #"
		} else if brand == "gitlab" {
			kind = "MR !"
		}
		fmt.Fprintf(&b, "%s %s%v: %s\n%s", label, kind, v["number"], str(v["title"]), str(v["url"]))
		if project := str(v["projectPath"]); project != "" {
			b.WriteString("\nProject: " + project)
		}
		if !issue {
			if base := str(v["baseRefName"]); base != "" {
				b.WriteString("\nBase: " + base)
			}
			if head := str(v["headRefName"]); head != "" {
				b.WriteString("\nHead: " + head)
			}
		}
		if body := str(v["body"]); body != "" {
			b.WriteString("\n\n" + body)
		}
		return b.String()
	}
	switch v["mode"] {
	case "base", "all", "uncommitted":
	default:
		return ""
	}
	fmt.Fprintf(&b, "BySpace review attachment (%s)\nCWD: %s", v["mode"], v["cwd"])
	if base := str(v["baseRef"]); base != "" {
		b.WriteString("\nBase: " + base)
	}
	comments, _ := v["comments"].([]any)
	if len(comments) == 0 {
		return ""
	}
	for i, raw := range comments {
		c, _ := raw.(result)
		name := str(c["filePath"])
		side := str(c["side"])
		if !fs.ValidPath(name) || privateFile.MatchString(name) || strings.ContainsAny(name, "\\:\x00") || (side != "new" && side != "old") || !positiveLine(c["lineNumber"]) {
			return ""
		}
		ctx, _ := c["context"].(result)
		target, _ := ctx["targetLine"].(result)
		if target[side+"LineNumber"] != c["lineNumber"] {
			return ""
		}
		fmt.Fprintf(&b, "\n\nComment %d: %s:%s:%v\n%s\n%s", i+1, name, side, c["lineNumber"], str(c["body"]), str(ctx["hunkHeader"]))
		lines, _ := ctx["lines"].([]any)
		found := false
		for _, raw := range lines {
			line, _ := raw.(result)
			marker := map[string]string{"add": "+", "remove": "-", "context": " "}[str(line["type"])]
			if marker == "" {
				return ""
			}
			prefix := "  "
			if reflect.DeepEqual(line, target) {
				found = true
				prefix = "> "
			}
			b.WriteString("\n" + prefix)
			for _, key := range []string{"oldLineNumber", "newLineNumber"} {
				value, ok := line[key]
				if !ok {
					return ""
				}
				if value == nil {
					value = "-"
				} else if !positiveLine(value) {
					return ""
				}
				fmt.Fprintf(&b, "%2v ", value)
			}
			b.WriteString(marker + str(line["content"]))
		}
		if !found {
			return ""
		}
	}
	return b.String()
}
