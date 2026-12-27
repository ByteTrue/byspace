package skills

import (
	"path"
	"regexp"
	"strings"
)

// Consume the whole link so a code span in its label is not another dependency.
var pointer = regexp.MustCompile("(?i)\\[[^]]*\\]\\(([^)]*)(?:\\)|$)|`([^`]+\\.md(?:#[^`]+)?)`")

// Reference describes an inline Markdown target or a code-span filename.
type Reference struct {
	Target, Before, After string
	Code                  bool
}

// References returns the actual destinations in a line of instruction text.
func References(line string) []Reference {
	var refs []Reference
	for _, match := range pointer.FindAllStringSubmatch(line, -1) {
		prefix, rest, _ := strings.Cut(line, match[0])
		line = rest
		target := match[1]
		if match[2] != "" {
			target = match[2]
		} else {
			target, _, _ = strings.Cut(strings.TrimSpace(target), ` "`)
		}
		target = strings.ReplaceAll(strings.Trim(target, "<>"), "\\", "/")
		refs = append(refs, Reference{Target: target, Before: prefix, After: rest, Code: match[2] != ""})
	}
	return refs
}

// LocalTargets names only the relative files a custom skill actually uses.
func LocalTargets(body string) map[string]bool {
	targets := map[string]bool{}
	for line := range strings.SplitSeq(body, "\n") {
		for _, ref := range References(line) {
			name, _, _ := strings.Cut(ref.Target, "#")
			if name != "" {
				targets[path.Clean(name)] = true
			}
		}
	}
	return targets
}
