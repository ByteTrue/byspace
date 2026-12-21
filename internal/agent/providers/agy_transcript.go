package providers

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const agyCreatedMarker = "Created the following subagent:"
const agyReadChunk = 256 * 1024
const agyMaxLine = 8 * 1024 * 1024

var agySessionID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
var agySender = regexp.MustCompile(`\bsender=([^\s\]]+)`)
var agyMessageTime = regexp.MustCompile(`\btimestamp=([^\s\]]+)`)
var agyIdle = regexp.MustCompile(`^Subagent\s+([^\s]+)\s+has gone idle\.?$`)

type agyTranscriptStep struct {
	Index     *int         `json:"step_index"`
	Type      string       `json:"type"`
	Status    string       `json:"status"`
	CreatedAt string       `json:"created_at"`
	Content   string       `json:"content"`
	Thinking  string       `json:"thinking"`
	Error     string       `json:"error"`
	Calls     []agyRawCall `json:"tool_calls"`
}
type agyRawCall struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}
type agyCreatedChild struct {
	ID         string   `json:"conversationId"`
	LogURI     string   `json:"logAbsoluteUri"`
	Workspaces []string `json:"workspaceUris"`
}

// Each reader is confined to one native conversation below the launch's app-data root.
// Native log URIs do not grant access outside that conversation, including through symlinks.
type agyTranscript struct {
	base, id, path string
	offset         int64
	pending        []byte
	dropping       bool
}

func agyTranscriptPath(base, id string) string {
	return filepath.Join(base, "brain", id, ".system_generated", "logs", "transcript.jsonl")
}
func agyWithin(base, path string) bool {
	rel, err := filepath.Rel(base, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
func agyFileURI(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	path := u.Path
	if len(path) > 2 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	return filepath.FromSlash(path)
}
func (r *agyTranscript) open() *os.File {
	base, err := filepath.EvalSymlinks(r.base)
	if err != nil {
		return nil
	}
	path, err := filepath.EvalSymlinks(r.path)
	if err != nil {
		return nil
	}
	if !agyWithin(filepath.Join(base, "brain", r.id), path) {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil
	}
	return file
}
func (r *agyTranscript) seekEnd() {
	file := r.open()
	if file == nil {
		return
	}
	defer file.Close()
	if info, err := file.Stat(); err == nil {
		r.offset = info.Size()
		r.pending = nil
		r.dropping = false
	}
}
func (r *agyTranscript) end() int64 {
	file := r.open()
	if file == nil {
		return r.offset
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return r.offset
	}
	return info.Size()
}
func (r *agyTranscript) read(end int64) []agyTranscriptStep {
	file := r.open()
	if file == nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil
	}
	if info.Size() < r.offset {
		r.offset = 0
		r.pending = nil
		r.dropping = false
	}
	limit := min(info.Size(), end)
	if limit > r.offset+agyMaxLine {
		limit = r.offset + agyMaxLine
	}
	var steps []agyTranscriptStep
	for r.offset < limit {
		size := min(int64(agyReadChunk), limit-r.offset)
		chunk := make([]byte, size)
		n, err := file.ReadAt(chunk, r.offset)
		r.offset += int64(n)
		chunk = chunk[:n]
		for len(chunk) > 0 {
			end := bytes.IndexByte(chunk, '\n')
			complete := end >= 0
			if !complete {
				end = len(chunk)
			}
			if !r.dropping {
				r.pending = append(r.pending, chunk[:end]...)
				if len(r.pending) > agyMaxLine {
					r.pending = nil
					r.dropping = true
				}
			}
			if !complete {
				break
			}
			if !r.dropping {
				var step agyTranscriptStep
				if json.Unmarshal(r.pending, &step) == nil && step.Type != "" {
					steps = append(steps, step)
				}
			}
			r.pending = nil
			r.dropping = false
			chunk = chunk[end+1:]
		}
		if err != nil || n == 0 {
			break
		}
	}
	return steps
}
func agyDecodeArgs(args map[string]any) map[string]any {
	out := make(map[string]any, len(args))
	for key, value := range args {
		if text, ok := value.(string); ok {
			var decoded any
			if json.Unmarshal([]byte(text), &decoded) == nil {
				value = decoded
			} else if strings.HasPrefix(text, `"`) { // agy truncates long JSON-encoded arguments mid-string.
				// Only a trailing incomplete escape needs trimming, not the valid prefix.
				for end := len(text); end >= max(1, len(text)-6); end-- {
					if json.Unmarshal([]byte(text[:end]+`"`), &decoded) == nil {
						value = decoded
						break
					}
				}
			}
		}
		out[key] = value
	}
	return out
}
func agyString(values map[string]any, key string) string {
	text, _ := values[key].(string)
	return strings.TrimSpace(text)
}
func agyParseCreated(content string) (agyCreatedChild, bool) {
	var child agyCreatedChild
	i := strings.Index(content, agyCreatedMarker)
	if i < 0 {
		return child, false
	}
	text := content[i+len(agyCreatedMarker):]
	i = strings.IndexByte(text, '{')
	if i < 0 {
		return child, false
	}
	if json.NewDecoder(strings.NewReader(text[i:])).Decode(&child) != nil || !agySessionID.MatchString(child.ID) {
		return child, false
	}
	return child, true
}
func agyBody(content string) string {
	if i := strings.Index(content, "content="); i >= 0 {
		content = content[i+8:]
	}
	content = strings.TrimSuffix(strings.TrimSpace(content), "</SYSTEM_MESSAGE>")
	return strings.TrimSpace(content)
}
func agyTime(raw string) time.Time {
	parsed, _ := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	return parsed
}
func agyStepTime(step agyTranscriptStep) time.Time {
	if match := agyMessageTime.FindStringSubmatch(step.Content); len(match) > 1 {
		if parsed := agyTime(match[1]); !parsed.IsZero() {
			return parsed
		}
	}
	return agyTime(step.CreatedAt)
}
func agyStripHeaders(content string) string {
	for strings.HasPrefix(content, "Created At:") || strings.HasPrefix(content, "Completed At:") {
		i := strings.IndexByte(content, '\n')
		if i < 0 {
			return ""
		}
		content = content[i+1:]
	}
	return content
}
func agyCompletedTime(step agyTranscriptStep) time.Time {
	for _, line := range strings.Split(step.Content, "\n") {
		if strings.HasPrefix(line, "Completed At:") {
			return agyTime(strings.TrimPrefix(line, "Completed At:"))
		}
		if !strings.HasPrefix(line, "Created At:") {
			break
		}
	}
	return agyStepTime(step)
}
func agyTerminal(status string) string {
	switch status {
	case "ERROR":
		return "failed"
	case "CANCELED":
		return "canceled"
	}
	return "completed"
}

func agyAppData(args, env []string, config map[string]any) string {
	if wrap := config["wrap"]; wrap != nil {
		switch value := wrap.(type) {
		case []any:
			if len(value) > 0 {
				return ""
			}
		case []string:
			if len(value) > 0 {
				return ""
			}
		default:
			return ""
		}
	}
	flags := map[string]string{}
	for i := 0; i < len(args); i++ {
		name, value, hasValue := strings.Cut(args[i], "=")
		name = strings.ReplaceAll(name, "_", "-")
		if name == "--remote-agent" && (!hasValue || (value != "false" && value != "0")) {
			return ""
		}
		if name != "--gemini-dir" && name != "--app-data-dir" {
			continue
		}
		if !hasValue && i+1 < len(args) {
			i++
			value = args[i]
		}
		flags[name] = strings.TrimSpace(value)
	}
	values := map[string]string{}
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			values[key] = value
		}
	}
	home := values["HOME"]
	if home == "" {
		home = values["USERPROFILE"]
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	gemini := flags["--gemini-dir"]
	if gemini == "" {
		gemini = ".gemini"
	}
	if !filepath.IsAbs(gemini) {
		gemini = filepath.Join(home, gemini)
	}
	app := flags["--app-data-dir"]
	if app != "" {
		if !filepath.IsAbs(app) {
			app = filepath.Join(gemini, app)
		}
	} else if flags["--gemini-dir"] == "" && strings.TrimSpace(values["ANTIGRAVITY_HOME"]) != "" {
		app = strings.TrimSpace(values["ANTIGRAVITY_HOME"])
	} else {
		app = filepath.Join(gemini, "antigravity-cli")
	}
	absolute, err := filepath.Abs(app)
	if err != nil {
		return ""
	}
	return absolute
}
