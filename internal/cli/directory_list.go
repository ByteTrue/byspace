package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/ByteTrue/byspace/internal/daemon"
	"golang.org/x/term"
)

const directoryHelp = `  --home <path>                        Local data directory (BYSPACE_HOME or ~/.byspace)
  -h, --help                           Show help
  -v, --version                        Print the version
  -o, --format <table|cli|json|yaml>    Default: table
  --json                               Print structured output
  -q, --quiet                          Print IDs only
  --no-headers                         Omit the table heading
  --no-color                           Disable table styling
`

const listHelp = directoryHelp + `  --raw-json                           Legacy first-page response (BySpace)
`

// Output hints only. Never select a home or dispatch an operation here.
// Parsing can reject a duplicate --home before reaching the format flag.
type directoryOutput struct {
	cmd, format         string
	action              string
	list, help, version bool
}

func inspectDirectoryOutput(args []string) directoryOutput {
	var d directoryOutput
	var jsonFlag bool
	for i := 0; i < len(args); i++ {
		flag, value, inline := strings.Cut(args[i], "=")
		if d.cmd == "workspace" && workspaceValueFlag(flag) {
			if !inline {
				i++
			}
			continue
		}
		if d.action != "" && !strings.HasPrefix(flag, "-") {
			continue
		}
		switch flag {
		case "--home", "--host", "--timeout", "-o", "--format":
			if !inline && i+1 < len(args) {
				i++
				value = args[i]
			}
			if flag == "-o" || flag == "--format" {
				d.format = strings.ToLower(strings.TrimSpace(value))
			}
		case "--json":
			jsonFlag = true
		case "-h", "--help", "help":
			d.help = true
		case "-v", "--version":
			d.version = true
		case "wait":
			if inline || (d.cmd != "" && d.cmd != "agent") {
				return directoryOutput{}
			}
			d.cmd, d.action = "agent", "wait"
		case "project", "workspace", "agent":
			if d.cmd != "" || inline {
				return directoryOutput{}
			}
			d.cmd = flag
		case "ls":
			if d.cmd == "" || d.list || inline {
				return directoryOutput{}
			}
			d.list = true
		case "create", "rename", "delete", "setup", "archive":
			if d.list || !(d.cmd == "project" && projectUsage[flag] != "" || d.cmd == "workspace" && workspaceUsage[flag] != "") {
				return directoryOutput{}
			}
			d.action = flag
		default:
			if !strings.HasPrefix(flag, "-") {
				return directoryOutput{}
			}
		}
	}
	if d.cmd == "" || d.cmd == "agent" && d.action != "wait" {
		return directoryOutput{}
	}
	if jsonFlag {
		d.format = "json"
	}
	return d
}

func (d directoryOutput) usage() string {
	if d.action == "wait" {
		return "Usage: byspace agent wait <id or prefix> [--timeout <duration>]\n\nWait until idle, permission or error. Default: no limit. Use seconds or a duration such as 2m30s.\n\nOptions:\n" + directoryHelp
	}
	if d.cmd == "workspace" && d.action != "" {
		return "Usage: byspace workspace " + workspaceUsage[d.action] + "\n\nOptions:\n" + directoryHelp
	}
	if d.action != "" {
		return "Usage: byspace project " + projectUsage[d.action] + "\n\nOptions:\n" + directoryHelp
	}
	description := "List projects"
	if d.cmd == "workspace" {
		description = "List active workspaces (--background includes hidden workspaces)"
	}
	if d.list {
		return "Usage: byspace " + d.cmd + " ls [options]\n\n" + description + "\n\nOptions:\n" + listHelp
	}
	if d.cmd == "project" {
		return "Usage: byspace project [options] [command]\n\nManage projects\n\nCommands:\n  " +
			projectUsage["create"] + "\n  ls  List projects\n  " + projectUsage["rename"] + "\n  " + projectUsage["delete"] + "\n\nOptions:\n" + directoryHelp
	}
	return "Usage: byspace workspace [options] [command]\n\nManage workspaces\n\nCommands:\n  create  Create a workspace\n  ls  " + description + "\n  rename  Set or reset the title\n  setup  Run an approved worktree setup\n  archive  Archive a workspace\n\nOptions:\n" + directoryHelp
}

type listOptions struct {
	format                         string
	quiet, noHeaders, noColor, raw bool
}

func (o options) directoryList() bool {
	return (o.cmd == "project" || o.cmd == "workspace") && len(o.args) == 1 && o.args[0] == "ls"
}

type listColumn struct {
	title, key string
	width      int
}

var projectColumns = []listColumn{
	{"PROJECT ID", "projectId", 20}, {"NAME", "name", 24}, {"KIND", "kind", 10}, {"PATH", "path", 42},
}
var workspaceColumns = []listColumn{
	{"WORKSPACE ID", "workspaceId", 20}, {"PROJECT", "project", 20}, {"NAME", "name", 22},
	{"ISOLATION", "isolation", 10}, {"STATUS", "status", 10}, {"CWD", "cwd", 42},
	{"", "background", 0}, // Structured output only.
}

type listRow []any

func projectListRow(m result) listRow {
	return listRow{m["projectId"], m["projectDisplayName"], m["projectKind"], m["projectRootPath"]}
}

func workspaceListRow(m result) listRow {
	project := m["projectDisplayName"]
	if project == nil {
		project = "No project"
	}
	isolation := "local"
	if m["workspaceKind"] == "worktree" {
		isolation = "worktree"
	} else if m["projectId"] == nil || m["isPaseoOwnedDirectory"] == true {
		isolation = "managed"
	}
	return listRow{m["id"], project, m["name"], isolation, m["status"], m["workspaceDirectory"], m["background"] == true}
}

type listReader func(context.Context, string, daemon.AccessRequest) (result, error)

func readDirectoryList(ctx context.Context, o options, read listReader) (result, error) {
	req := daemon.AccessRequest{Type: "project.list.request", ListRows: true}
	key, projectRow := "projects", projectListRow
	if o.cmd == "workspace" {
		req.Type = "fetch_workspaces_request"
		_, req.IncludeBackground = o.workspace["--background"]
		key, projectRow = "entries", workspaceListRow
	}
	rows := []listRow{}
	cursors := map[string]bool{}
	for {
		page, err := read(ctx, o.home, req)
		if err != nil {
			return nil, err
		}
		entries, ok := page[key].([]any)
		if !ok {
			return nil, errors.New("INVALID_RESPONSE: missing list")
		}
		for _, item := range entries {
			m, _ := item.(result)
			row := projectRow(m)
			if id, _ := row[0].(string); id == "" {
				return nil, errors.New("INVALID_RESPONSE: missing list ID")
			}
			rows = append(rows, row)
		}
		if o.cmd == "project" {
			break
		}
		info, _ := page["pageInfo"].(result)
		next, _ := info["nextCursor"].(string)
		if next == "" && info["hasMore"] == false {
			break
		}
		if next == "" || cursors[next] {
			return nil, errors.New("INVALID_RESPONSE: missing or repeated workspace cursor")
		}
		cursors[next] = true
		req.WorkspaceListCursor = next
	}
	return result{"rows": rows}, nil
}

func displayCell(v any) string {
	if v == nil {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, fmt.Sprint(v))
}

func writeDirectoryList(w io.Writer, o options, rows []listRow) error {
	cols := projectColumns
	if o.cmd == "workspace" {
		cols = workspaceColumns
		if _, ok := o.workspace["--background"]; ok && !o.json && o.format != "yaml" {
			cols = append([]listColumn(nil), workspaceColumns...)
			cols[len(cols)-1] = listColumn{"BACKGROUND", "background", 8}
		}
	}
	return writeDirectoryRows(w, o, cols, rows)
}

func writeDirectoryRows(w io.Writer, o options, cols []listColumn, rows []listRow) error {
	if o.quiet {
		for _, row := range rows {
			if _, err := fmt.Fprintln(w, displayCell(row[0])); err != nil {
				return err
			}
		}
		return nil
	}
	if o.format == "json" || o.format == "yaml" {
		return writeStructuredRows(w, cols, rows, o.format == "yaml", o.directoryList())
	}
	if len(rows) == 0 {
		return nil
	}
	bold := false
	if file, ok := w.(*os.File); ok && !o.noColor && os.Getenv("NO_COLOR") == "" {
		bold = term.IsTerminal(int(file.Fd()))
	}
	return writeListTable(w, cols, rows, !o.noHeaders, bold)
}

// Both formats use the schema's key order. Quoted JSON strings are YAML 1.2
// scalars too, including Windows paths and names like "true" or "001".
func writeStructuredRows(w io.Writer, cols []listColumn, rows []listRow, yaml, list bool) error {
	if len(rows) == 0 {
		_, err := fmt.Fprintln(w, "[]")
		return err
	}
	var b strings.Builder
	indent := ""
	if list {
		indent = "  "
	}
	if !yaml && list {
		b.WriteString("[\n")
	}
	for i, row := range rows {
		if !yaml {
			b.WriteString(indent + "{\n")
		}
		for j, col := range cols {
			value, err := json.Marshal(row[j])
			if err != nil {
				return err
			}
			if yaml {
				if list && j == 0 {
					b.WriteString("- ")
				} else {
					b.WriteString(indent)
				}
				fmt.Fprintf(&b, "%s: %s\n", col.key, value)
			} else {
				fmt.Fprintf(&b, "%s  %q: %s", indent, col.key, value)
				if j+1 < len(cols) {
					b.WriteByte(',')
				}
				b.WriteByte('\n')
			}
		}
		if !yaml {
			b.WriteString(indent + "}")
			if i+1 < len(rows) {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
	}
	if !yaml && list {
		b.WriteString("]\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeListTable(w io.Writer, cols []listColumn, rows []listRow, headers, bold bool) error {
	widths := make([]int, len(cols))
	width := func(s string) int { return len(utf16.Encode([]rune(s))) }
	for j, col := range cols {
		if col.title == "" {
			continue
		}
		widths[j] = max(col.width, width(col.title))
		for _, row := range rows {
			widths[j] = max(widths[j], width(displayCell(row[j])))
		}
	}
	line := func(row listRow) error {
		cells := []string{}
		for j, col := range cols {
			if col.title == "" {
				continue
			}
			s := col.title
			if row != nil {
				s = displayCell(row[j])
				if col.key == "background" {
					s = ""
					if row[j] == true {
						s = "yes"
					}
				}
			}
			cells = append(cells, s+strings.Repeat(" ", widths[j]-width(s)))
		}
		s := strings.Join(cells, "  ")
		if row == nil && bold {
			s = "\x1b[1m" + s + "\x1b[22m"
		}
		_, err := fmt.Fprintln(w, s)
		return err
	}
	if headers {
		if err := line(nil); err != nil {
			return err
		}
	}
	for _, row := range rows {
		if err := line(row); err != nil {
			return err
		}
	}
	return nil
}
