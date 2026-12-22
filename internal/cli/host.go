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

	"github.com/coder/websocket"
)

type hostMetaFlag []string

func (f *hostMetaFlag) String() string { return strings.Join(*f, ",") }
func (f *hostMetaFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

type hostStringFlag []string

func (f *hostStringFlag) String() string { return strings.Join(*f, ",") }
func (f *hostStringFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

func parseHostMetadata(values []string) (map[string]string, error) {
	metadata := map[string]string{}
	for _, entry := range values {
		split := strings.Index(entry, "=")
		if split < 1 {
			return nil, errors.New("invalid_metadata: Metadata must use key=value")
		}
		metadata[entry[:split]] = entry[split+1:]
	}
	return metadata, nil
}

func hostRPC(ctx context.Context, ws *websocket.Conn, request map[string]any, wantType string) (map[string]any, error) {
	raw, err := json.Marshal(map[string]any{"type": "session", "message": request})
	if err != nil {
		return nil, err
	}
	if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
		return nil, err
	}
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return nil, err
		}
		var env struct {
			Type    string          `json:"type"`
			Reason  string          `json:"reason"`
			Message json.RawMessage `json:"message"`
		}
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		if env.Type == "hello.rejected" {
			reason := strings.TrimSpace(env.Reason)
			if reason == "" {
				reason = "connection refused"
			}
			return nil, fmt.Errorf("authentication_failed: daemon rejected hello: %s", reason)
		}
		if env.Type != "session" {
			continue
		}
		var msg struct {
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		}
		if err := json.Unmarshal(env.Message, &msg); err != nil {
			continue
		}
		if msg.Type == "rpc_error" {
			code, _ := msg.Payload["code"].(string)
			message, _ := msg.Payload["error"].(string)
			if strings.TrimSpace(message) == "" {
				message = "the daemon rejected the request"
			}
			if code != "" {
				return nil, fmt.Errorf("%s: %s", code, message)
			}
			return nil, errors.New(message)
		}
		if msg.Type != wantType {
			continue
		}
		return msg.Payload, nil
	}
}

func printHostJSON(stdout io.Writer, value any) error {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, string(encoded))
	return err
}

func hostList(ctx context.Context, ws *websocket.Conn) ([]any, error) {
	payload, err := hostRPC(ctx, ws, map[string]any{
		"type": "hosts.list.request", "requestId": "cli_hosts_list",
	}, "hosts.list.response")
	if err != nil {
		return nil, err
	}
	directory, _ := payload["directory"].(map[string]any)
	hosts, _ := directory["hosts"].([]any)
	if hosts == nil {
		hosts = []any{}
	}
	return hosts, nil
}

func findHostEntry(hosts []any, id string) (map[string]any, error) {
	for _, raw := range hosts {
		entry, _ := raw.(map[string]any)
		if entry != nil && entry["registrationId"] == id {
			return entry, nil
		}
	}
	return nil, fmt.Errorf("host_unknown: Unknown registration %s", id)
}

func printHostText(stdout io.Writer, host map[string]any) {
	label, _ := host["label"].(string)
	if label == "" {
		label = "-"
	}
	server, _ := host["serverId"].(string)
	if server == "" {
		server = "-"
	}
	fmt.Fprintf(stdout, "%s\t%s\t%s\t%v\t%v\n",
		host["registrationId"], label, server, host["enabled"], host["status"])
}

func writeHostResult(stdout io.Writer, asJSON bool, value any) error {
	if asJSON {
		return printHostJSON(stdout, value)
	}
	if host, ok := value.(map[string]any); ok {
		printHostText(stdout, host)
		return nil
	}
	if hosts, ok := value.([]any); ok {
		for _, raw := range hosts {
			if host, ok := raw.(map[string]any); ok {
				printHostText(stdout, host)
			}
		}
		return nil
	}
	_, _ = fmt.Fprintln(stdout, value)
	return nil
}

func hostFlagTakesValue(name string) bool {
	switch name {
	case "--addr", "--label", "--connection", "--meta", "--remove-meta", "--source-key", "--scope":
		return true
	default:
		return false
	}
}

// reorderHostFlags lets flags appear before or after positional arguments, matching the other
// CLI subcommands while keeping the standard flag package parser.
func reorderHostFlags(args []string) []string {
	flags := make([]string, 0, len(args))
	positionals := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positionals = append(positionals, arg)
			continue
		}
		flags = append(flags, arg)
		if strings.Contains(arg, "=") {
			continue
		}
		if hostFlagTakesValue(arg) && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return append(flags, positionals...)
}

func runHostCmd(args []string, stdout io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(stdout, `byspace host <ls|add|update|inspect|enable|disable|rm|open> [options]

  ls [--json]                         list saved connected hosts
  add <connection> [--label <name>] [--meta key=value] [--source-key <key>] [--json]
                                      save a connected host registration
  update <registration-id> [--label <name>] [--connection <connection>] [--replace-identity]
                           [--meta key=value] [--remove-meta key] [--json]
                                      update a host registration
  inspect <registration-id> [--json]  show one host registration
  enable|disable <registration-id> [--json]
                                      toggle a host registration
  rm <registration-id> [--json]       remove a host registration
  open <server-id> [--scope <id>] [--json]
                                      open a host link route through the daemon`)
		return nil
	}
	sub := args[0]
	rest := args[1:]
	if sub == "list" {
		sub = "ls"
	}
	if sub == "remove" {
		sub = "rm"
	}

	fs := flag.NewFlagSet("host "+sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addr := fs.String("addr", "", "daemon address")
	asJSON := fs.Bool("json", false, "output JSON")
	var meta hostMetaFlag
	var removeMeta hostStringFlag
	label := fs.String("label", "", "host label")
	connection := fs.String("connection", "", "host connection")
	replaceIdentity := fs.Bool("replace-identity", false, "accept a new destination identity")
	sourceKey := fs.String("source-key", "", "caller source key")
	scope := fs.String("scope", "cli", "route scope id")
	// Command-specific flags are accepted for every subcommand so flag parsing stays uniform.
	fs.Var(&meta, "meta", "set metadata key=value")
	fs.Var(&removeMeta, "remove-meta", "remove a metadata key")
	if err := fs.Parse(reorderHostFlags(rest)); err != nil {
		return err
	}
	positionals := fs.Args()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, *addr)
	if err != nil {
		return err
	}
	defer ws.CloseNow()

	switch sub {
	case "ls":
		hosts, err := hostList(ctx, ws)
		if err != nil {
			return err
		}
		return writeHostResult(stdout, *asJSON, hosts)
	case "add":
		if len(positionals) < 1 {
			return errors.New("host add requires a connection string")
		}
		metadata, err := parseHostMetadata(meta)
		if err != nil {
			return err
		}
		input := map[string]any{"connection": positionals[0]}
		if flagWasSet(fs, "label") {
			input["label"] = *label
		}
		if len(metadata) > 0 {
			input["metadata"] = metadata
		}
		if flagWasSet(fs, "source-key") {
			input["sourceKey"] = *sourceKey
		}
		payload, err := hostRPC(ctx, ws, map[string]any{
			"type": "hosts.add.request", "requestId": "cli_hosts_add", "input": input,
		}, "hosts.add.response")
		if err != nil {
			return err
		}
		return writeHostResult(stdout, *asJSON, payload["host"])
	case "inspect":
		if len(positionals) < 1 {
			return errors.New("host inspect requires a registration id")
		}
		hosts, err := hostList(ctx, ws)
		if err != nil {
			return err
		}
		host, err := findHostEntry(hosts, positionals[0])
		if err != nil {
			return err
		}
		if *asJSON {
			return printHostJSON(stdout, host)
		}
		return printHostJSON(stdout, host)
	case "update", "enable", "disable":
		if len(positionals) < 1 {
			return fmt.Errorf("host %s requires a registration id", sub)
		}
		hosts, err := hostList(ctx, ws)
		if err != nil {
			return err
		}
		existing, err := findHostEntry(hosts, positionals[0])
		if err != nil {
			return err
		}
		patch := map[string]any{}
		if sub == "enable" {
			patch["enabled"] = true
		} else if sub == "disable" {
			patch["enabled"] = false
		}
		if flagWasSet(fs, "label") {
			if *label == "" {
				patch["label"] = nil
			} else {
				patch["label"] = *label
			}
		}
		if flagWasSet(fs, "connection") {
			patch["connection"] = *connection
		}
		if *replaceIdentity {
			patch["replaceIdentity"] = true
		}
		if len(meta) > 0 || len(removeMeta) > 0 {
			metadata := map[string]string{}
			if existingMetadata, ok := existing["metadata"].(map[string]any); ok {
				for key, value := range existingMetadata {
					if text, ok := value.(string); ok {
						metadata[key] = text
					}
				}
			}
			added, err := parseHostMetadata(meta)
			if err != nil {
				return err
			}
			for key, value := range added {
				metadata[key] = value
			}
			for _, key := range removeMeta {
				delete(metadata, key)
			}
			patch["metadata"] = metadata
		}
		payload, err := hostRPC(ctx, ws, map[string]any{
			"type": "hosts.update.request", "requestId": "cli_hosts_update",
			"registrationId": positionals[0], "patch": patch,
		}, "hosts.update.response")
		if err != nil {
			return err
		}
		return writeHostResult(stdout, *asJSON, payload["host"])
	case "rm":
		if len(positionals) < 1 {
			return errors.New("host rm requires a registration id")
		}
		hosts, err := hostList(ctx, ws)
		if err != nil {
			return err
		}
		existing, err := findHostEntry(hosts, positionals[0])
		if err != nil {
			return err
		}
		if _, err := hostRPC(ctx, ws, map[string]any{
			"type": "hosts.remove.request", "requestId": "cli_hosts_remove",
			"registrationId": positionals[0],
		}, "hosts.remove.response"); err != nil {
			return err
		}
		return writeHostResult(stdout, *asJSON, existing)
	case "open":
		if len(positionals) < 1 {
			return errors.New("host open requires a server id")
		}
		payload, err := hostRPC(ctx, ws, map[string]any{
			"type": "hosts.route.open.request", "requestId": "cli_hosts_open",
			"serverId": positionals[0], "scopeId": *scope,
		}, "hosts.route.open.response")
		if err != nil {
			return err
		}
		if *asJSON {
			return printHostJSON(stdout, map[string]any{
				"serverId": positionals[0], "scopeId": *scope, "routeId": payload["routeId"],
			})
		}
		_, _ = fmt.Fprintln(stdout, payload["routeId"])
		return nil
	default:
		return fmt.Errorf("unknown host command %q", sub)
	}
}
