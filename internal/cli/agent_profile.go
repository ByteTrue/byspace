package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/server"
	"github.com/coder/websocket"
)

// A repeated selection must not silently replace an earlier one, including --profile.
func launchFlag(fs *flag.FlagSet, name, usage string) *string {
	var value string
	fs.Func(name, usage, func(text string) error {
		if value != "" {
			return fmt.Errorf("--%s may only be set once", name)
		}
		value = strings.TrimSpace(text)
		if value == "" {
			return fmt.Errorf("--%s cannot be empty", name)
		}
		return nil
	})
	return &value
}

func loadAgentProfiles(ctx context.Context, ws *websocket.Conn, target string) ([]server.AgentProfileSummary, error) {
	if err := sendSessionReq(ctx, ws, map[string]any{"type": "agent.profile.list.request", "requestId": "cli_agent_profiles", "target": target}); err != nil {
		return nil, err
	}
	resp, err := waitSessionResp(ctx, ws, "agent.profile.list.response", "")
	if err != nil {
		return nil, err
	}
	if msg, _ := resp["error"].(string); msg != "" {
		return nil, errors.New(msg)
	}
	data, err := json.Marshal(resp["profiles"])
	if err != nil {
		return nil, err
	}
	var profiles []server.AgentProfileSummary
	if err := json.Unmarshal(data, &profiles); err != nil {
		return nil, err
	}
	return profiles, nil
}

const agentProfileUsage = `byspace agent profile ls [--addr host:port] [--json]
  byspace agent profile show [--addr host:port] [--json] <id-or-name>
  byspace run --profile <id-or-name> <prompt>
  byspace run --provider <provider>/<model> <prompt>
  byspace run --provider <provider> --model <model> <prompt>`

func runAgentProfile(args []string, stdout io.Writer) (err error) {
	var sub string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("agent profile", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addr := fs.String("addr", "", "daemon address")
	asJSON := fs.Bool("json", false, "print a single JSON result, including on failure")
	defer reportJSONError(stdout, asJSON, &err)
	if err := fs.Parse(args); sub == "help" || errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, agentProfileUsage)
		fmt.Fprintln(stdout, "With --json, failures write an error object to stdout and exit nonzero.")
		return nil
	} else if err != nil {
		return err
	}
	target := strings.TrimSpace(fs.Arg(0))
	show := sub == "show" && target != "" && fs.NArg() == 1
	list := (sub == "ls" || sub == "list") && fs.NArg() == 0
	if !show && !list {
		return errors.New("usage: byspace agent profile ls [--json] | show [--json] <id-or-name>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	profiles, err := loadAgentProfiles(ctx, ws, target)
	if err != nil {
		return err
	}
	if show {
		if len(profiles) != 1 {
			return errors.New("expected one Agent profile")
		}
		enc := json.NewEncoder(stdout)
		if !*asJSON {
			enc.SetIndent("", "  ")
		}
		return enc.Encode(profiles[0])
	}
	if *asJSON {
		return json.NewEncoder(stdout).Encode(profiles)
	}
	var rows [][]string
	for _, p := range profiles {
		rows = append(rows, []string{p.ID, p.Name, p.Provider, p.Model, p.Tier, p.Notes})
	}
	return renderTable(stdout, []string{"ID", "NAME", "PROVIDER", "MODEL", "TIER", "NOTES"}, rows)
}
