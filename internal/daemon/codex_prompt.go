package daemon

import (
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

func (c *codexProcess) workspaceSkills(cwd string) []result {
	reply, err := c.request("skills/list", result{"cwds": []string{cwd}}, nil)
	if err != nil {
		return nil
	}
	var skills []result
	for _, entry := range array(reply["data"]) {
		if object(entry)["cwd"] != cwd {
			continue
		}
		for _, raw := range array(object(entry)["skills"]) {
			s := object(raw)
			if s["enabled"] == true && str(s["name"]) != "" {
				skills = append(skills, s)
			}
		}
	}
	return skills
}

func promptBody(home, name string) (string, bool) {
	file := name + ".md"
	if name == "" || !filepath.IsLocal(file) || strings.ContainsAny(name, "/\\:") {
		return "", false
	}
	root := promptRoot(home)
	if root == nil {
		return "", false
	}
	defer root.Close()
	info, err := root.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	f, err := root.Open(file)
	if err != nil {
		return "", false
	}
	defer f.Close()
	const maxSize = 4 << 20
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(data) > maxSize {
		return "", false
	}
	raw := string(data)
	first, rest, _ := strings.Cut(raw, "\n")
	if strings.TrimSpace(first) == "---" {
		for rest != "" {
			line, tail, _ := strings.Cut(rest, "\n")
			if strings.TrimSpace(line) == "---" {
				return tail, true
			}
			rest = tail
		}
	}
	return raw, true
}

// Quoted values may contain whitespace. Leave unquoted Windows paths intact.
func promptTokens(args string) []string {
	var tokens []string
	var token strings.Builder
	flush := func() {
		if token.Len() > 0 {
			tokens = append(tokens, token.String())
			token.Reset()
		}
	}
	var quote rune
	escaped := false
	for _, ch := range args {
		if quote != 0 {
			if escaped {
				switch ch {
				case 'n':
					ch = '\n'
				case 't':
					ch = '\t'
				case quote, '\\':
				default:
					token.WriteRune('\\')
				}
				escaped = false
			} else if ch == '\\' {
				escaped = true
				continue
			} else if ch == quote {
				quote = 0
				continue
			}
		} else if ch == '\'' || ch == '"' {
			quote = ch
			continue
		} else if unicode.IsSpace(ch) {
			flush()
			continue
		}
		token.WriteRune(ch)
	}
	if escaped {
		token.WriteRune('\\')
	}
	flush()
	return tokens
}

var promptVariable = regexp.MustCompile("\\$(\\$|ARGUMENTS|[1-9]|[\\w.-]+)")

func expandPrompt(body, args string) string {
	args = strings.TrimSpace(args)
	named := map[string]string{}
	var pos []string
	for _, token := range promptTokens(args) {
		if k, v, ok := strings.Cut(token, "="); ok && k != "" {
			named[k] = v
		} else {
			pos = append(pos, token)
		}
	}
	return promptVariable.ReplaceAllStringFunc(body, func(match string) string {
		key := match[1:]
		switch key {
		case "$":
			return "$"
		case "ARGUMENTS":
			return args
		}
		if key[0] >= '1' && key[0] <= '9' {
			i := int(key[0] - '1')
			if i < len(pos) {
				return pos[i]
			}
			return ""
		}
		for end := len(key); end > 0; end-- {
			if end < len(key) && key[end] != '.' && key[end] != '-' {
				continue
			}
			if val, ok := named[key[:end]]; ok {
				return val + key[end:]
			}
		}
		return match
	})
}

func (c *codexProcess) resolveUserText(cwd, text string, plain bool) (string, []result) {
	if plain {
		trimmed := strings.TrimSpace(text)
		if invocation, ok := strings.CutPrefix(trimmed, "/prompts:"); ok {
			name, args := invocation, ""
			if i := strings.IndexFunc(invocation, unicode.IsSpace); i >= 0 {
				name, args = invocation[:i], invocation[i:]
			}
			if body, found := promptBody(c.home, name); found {
				args, skills := c.resolveSkills(cwd, args)
				return expandPrompt(body, args), skills
			}
		}
	}
	return c.resolveSkills(cwd, text)
}

func (c *codexProcess) resolveSkills(cwd, text string) (string, []result) {
	if !strings.Contains(text, "/") {
		return text, nil
	}
	var paths map[string]string
	seen := map[string]bool{}
	var blocks []result
	var out strings.Builder
	start := 0
	for _, word := range strings.Fields(text) {
		offset := start + strings.Index(text[start:], word)
		out.WriteString(text[start:offset])
		start = offset + len(word)
		name := strings.TrimRight(word[1:], ".,!?;:)]}")
		if word[0] == '/' && name != "" && !strings.ContainsAny(name, "/\"'") {
			if paths == nil {
				paths = map[string]string{}
				for _, s := range c.workspaceSkills(cwd) {
					if key := str(s["name"]); paths[key] == "" {
						paths[key] = str(s["path"])
					}
				}
			}
			if path := paths[name]; path != "" {
				if !seen[name] {
					blocks = append(blocks, result{"type": "skill", "name": name, "path": path})
					seen[name] = true
				}
				word = "$" + word[1:]
			}
		}
		out.WriteString(word)
	}
	out.WriteString(text[start:])
	return out.String(), blocks
}
