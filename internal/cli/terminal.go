package cli

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/local"
)

func runTerminal(ctx context.Context, o options) (result, error) {
	invalid := errors.New("INVALID_OPTIONS: invalid terminal arguments")
	if len(o.args) == 0 {
		return nil, invalid
	}
	r := daemon.TerminalCommand{Action: o.args[0]}
	var args []string
	all, literal := false, false
	for rest := o.args[1:]; len(rest) > 0; {
		flag := rest[0]
		rest = rest[1:]
		switch flag {
		case "--all":
			all = true
		case "--literal", "-l":
			literal = true
		case "--ansi":
			r.ANSI = true
		case "--scrollback", "-S":
			n := 0
			r.Start = &n
		case "--cwd", "--workspace", "--name", "--profile", "--start", "--end":
			if len(rest) == 0 || rest[0] == "" {
				return nil, invalid
			}
			value := rest[0]
			rest = rest[1:]
			switch flag {
			case "--cwd":
				r.Cwd = value
			case "--workspace":
				r.WorkspaceID = value
			case "--name":
				r.Name = value
			case "--profile":
				r.Profile = value
			case "--start", "--end":
				n, err := strconv.Atoi(value)
				if err != nil {
					return nil, invalid
				}
				if flag == "--start" {
					r.Start = &n
				} else {
					r.End = &n
				}
			}
		default:
			args = append(args, flag)
		}
	}
	switch r.Action {
	case "ls", "create":
		if len(args) != 0 || all && (r.Action != "ls" || r.Cwd != "" || r.WorkspaceID != "") {
			return nil, invalid
		}
		if !all && (r.Cwd != "" || r.WorkspaceID == "") {
			if r.Cwd == "" {
				r.Cwd = "."
			}
			abs, err := local.SelectedDirectory(r.Cwd)
			if err != nil {
				return nil, err
			}
			r.Cwd = abs
		}
	case "kill", "capture", "send-keys":
		if len(args) == 0 || r.Action == "send-keys" && len(args) < 2 || r.Action != "send-keys" && len(args) != 1 {
			return nil, invalid
		}
		r.ID = args[0]
		if r.ID == "" {
			return nil, invalid
		}
		keys := map[string]string{"Enter": "\r", "Tab": "\t", "Escape": "\x1b", "Space": " ", "BSpace": "\x7f", "C-c": "\x03", "C-d": "\x04", "C-z": "\x1a", "C-l": "\x0c", "C-a": "\x01", "C-e": "\x05"}
		var data strings.Builder
		for _, s := range args[1:] {
			if v, ok := keys[s]; ok && !literal {
				s = v
			}
			data.WriteString(s)
		}
		r.Data = data.String()
	default:
		return nil, invalid
	}
	return daemon.Terminal(ctx, o.home, r)
}
