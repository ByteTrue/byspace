package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

type chiefCLICommand struct {
	Name         string
	Description  string
	ArgumentHint string
	Kind         string
	Source       string
	Scope        string
}

type chiefCLISession struct {
	ID           string
	Title        string
	MessageCount int
	ModifiedAt   string
	Active       bool
	Main         bool
	Archived     bool
}

func decodeChiefCLIField[T any](resp map[string]any, key string, target *T) error {
	data, err := json.Marshal(resp[key])
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

func runChiefReloadCmd(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("chief reload", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseInterspersedChiefFlags(fs, args); err != nil {
		return err
	}
	return doChiefTriggerCLI(*addr, "reload", false, *asJSON, stdout)
}

func runChiefInboxCmd(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("chief inbox", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseInterspersedChiefFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() == 2 && fs.Arg(0) == "ack" && strings.TrimSpace(fs.Arg(1)) != "" {
		batch := fs.Arg(1)
		resp, err := doChiefRPC(*addr, chiefWriteTimeout, map[string]any{"type": "chief.inbox.ack.request", "requestId": "cli_chief_inbox_ack", "batchId": batch}, "chief.inbox.ack.response")
		if err != nil {
			return err
		}
		if message := stringField(resp, "error"); message != "" {
			return errors.New(message)
		}
		if resp["batchId"] != batch {
			return errors.New("Chief inbox acknowledgment did not match the requested batch")
		}
		if *asJSON {
			return writeJSON(stdout, resp)
		}
		fmt.Fprintf(stdout, "Acknowledged review %s without replay.\n", batch)
		return nil
	}
	if fs.NArg() != 0 {
		return errors.New("usage: byspace chief inbox [ack <batch-id>] [--json]")
	}
	resp, err := doChiefRPC(*addr, chiefReadTimeout, map[string]any{"type": "chief.inbox.list.request", "requestId": "cli_chief_inbox"}, "chief.inbox.list.response")
	if err != nil {
		return err
	}
	if message := stringField(resp, "error"); message != "" {
		return errors.New(message)
	}
	if *asJSON {
		return writeJSON(stdout, resp)
	}
	var items []store.ChiefInboxEvent
	if err := decodeChiefCLIField(resp, "items", &items); err != nil {
		return err
	}
	if len(items) == 0 {
		fmt.Fprintln(stdout, "Chief inbox is empty.")
	}
	hasReview := false
	for _, item := range items {
		fmt.Fprintf(stdout, "%s %s %s %s → %s  event=%s turn=%s request=%s message=%s batch=%s delivery=%s", item.At, item.State, item.Kind, item.AgentID, item.ChiefID, item.EventID, item.TurnID, item.RequestID, item.MessageID, item.BatchID, item.Delivery)
		if item.Invalidated {
			fmt.Fprint(stdout, " draft=invalidated")
		}
		if item.ResultDigest != "" {
			fmt.Fprintf(stdout, " resultDigest=%s", item.ResultDigest)
		}
		fmt.Fprintln(stdout)
		if item.State == "review" {
			hasReview = true
		}
	}
	if hasReview {
		fmt.Fprintln(stdout, "Review the Chief and Worker timelines and delivery receipts. Never repeat uncertain actions or deliveries. Handle any confirmed omissions manually, then run byspace chief inbox ack <batch-id> to close that review.")
	}
	return nil
}

func runChiefInventoryCmd(args []string, stdout io.Writer, skills bool) error {
	fs := flag.NewFlagSet("chief inventory", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address")
	sessionKey := fs.String("session-key", "", "Chief platform session key")
	asJSON := fs.Bool("json", false, "output JSON")
	_ = fs.Bool("all", false, "include all native skills (compatibility no-op)")
	if err := parseInterspersedChiefFlags(fs, args); err != nil {
		return err
	}
	resp, err := doChiefRPC(*addr, chiefReadTimeout, map[string]any{
		"type": "chief.inventory.list.request", "requestId": "cli_chief_inventory", "sessionKey": strings.TrimSpace(*sessionKey),
	}, "chief.inventory.list.response")
	if err != nil {
		return err
	}
	if message := stringField(resp, "error"); message != "" {
		return errors.New(message)
	}
	if *asJSON {
		return writeJSON(stdout, resp)
	}
	var commands []chiefCLICommand
	if err := decodeChiefCLIField(resp, "commands", &commands); err != nil {
		return err
	}
	if skills {
		fmt.Fprintln(stdout, "🧩 Native Skills:")
	} else {
		fmt.Fprintln(stdout, "⚡ Native Commands:")
	}
	count := 0
	for _, command := range commands {
		isSkill := command.Kind == "skill" || command.Source == "skill"
		if isSkill != skills {
			continue
		}
		count++
		scope := strings.TrimSpace(command.Scope)
		if scope == "" {
			scope = strings.TrimSpace(command.Source)
		}
		fmt.Fprintf(stdout, "  /%s %s", command.Name, command.ArgumentHint)
		if scope != "" {
			fmt.Fprintf(stdout, " [%s]", scope)
		}
		if command.Description != "" {
			fmt.Fprintf(stdout, " — %s", command.Description)
		}
		fmt.Fprintln(stdout)
	}
	if count == 0 {
		fmt.Fprintln(stdout, "  (none)")
	}
	return nil
}

func runChiefSessionCmd(args []string, stdout io.Writer) error {
	sub := "list"
	if len(args) > 0 {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
		args = args[1:]
	}
	if sub == "handoff" {
		return runChiefHandoffCmd(args, stdout)
	}
	fs := flag.NewFlagSet("chief session", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address")
	sessionKey := fs.String("session-key", "", "Chief platform session key")
	asJSON := fs.Bool("json", false, "output JSON")
	showAll := fs.Bool("all", false, "show archived sessions")
	fs.BoolVar(showAll, "a", false, "show archived sessions")
	if err := parseInterspersedChiefFlags(fs, args); err != nil {
		return err
	}
	if sub == "ls" {
		sub = "list"
	}
	if sub == "list" && len(fs.Args()) > 0 && fs.Args()[0] == "all" {
		*showAll = true
	}
	if sub == "list" {
		resp, err := doChiefRPC(*addr, chiefReadTimeout, map[string]any{
			"type": "chief.session.list.request", "requestId": "cli_chief_session_list",
			"sessionKey": strings.TrimSpace(*sessionKey), "all": *showAll,
		}, "chief.session.list.response")
		if err != nil {
			return err
		}
		if message := stringField(resp, "error"); message != "" {
			return errors.New(message)
		}
		if *asJSON {
			return writeJSON(stdout, resp)
		}
		var sessions []chiefCLISession
		if err := decodeChiefCLIField(resp, "sessions", &sessions); err != nil {
			return err
		}
		archivedCount := 0
		if value, ok := resp["archivedCount"].(float64); ok {
			archivedCount = int(value)
		}
		fmt.Fprintf(stdout, "💬 Sessions for %s (visible: %d, archived: %d):\n\n", stringField(resp, "provider"), len(sessions), archivedCount)
		for _, session := range sessions {
			tags := make([]string, 0, 3)
			if session.Active {
				tags = append(tags, "ACTIVE")
			}
			if session.Main {
				tags = append(tags, "MAIN")
			}
			if session.Archived {
				tags = append(tags, "ARCHIVED")
			}
			modified := session.ModifiedAt
			if parsed, err := time.Parse(time.RFC3339Nano, modified); err == nil {
				modified = parsed.Local().Format("2006-01-02 15:04")
			}
			fmt.Fprintf(stdout, "  %-14s [%s] (%d msgs, %s) %s\n", session.ID, strings.Join(tags, ","), session.MessageCount, modified, session.Title)
		}
		if !*showAll && archivedCount > 0 {
			fmt.Fprintf(stdout, "\n(Use 'byspace chief session list --all' to view %d archived sessions)\n", archivedCount)
		}
		return nil
	}
	if sub != "main" && sub != "switch" && sub != "archive" && sub != "unarchive" {
		return fmt.Errorf("unknown chief session subcommand %q (expected list|main|switch|archive|unarchive)", sub)
	}
	target := ""
	if len(fs.Args()) > 0 {
		target = strings.TrimSpace(fs.Args()[0])
	}
	if sub == "switch" && target == "" {
		return errors.New("usage: byspace chief session switch <session_id>")
	}
	resp, err := doChiefRPC(*addr, chiefWriteTimeout, map[string]any{
		"type": "chief.session.manage.request", "requestId": "cli_chief_session_" + sub,
		"action": sub, "target": target, "sessionKey": strings.TrimSpace(*sessionKey),
	}, "chief.session.manage.response")
	if err != nil {
		return err
	}
	if message := stringField(resp, "error"); message != "" {
		return errors.New(message)
	}
	if *asJSON {
		return writeJSON(stdout, resp)
	}
	count := 0
	if value, ok := resp["count"].(float64); ok {
		count = int(value)
	}
	switch sub {
	case "main":
		fmt.Fprintf(stdout, "🏠 Switched active session back to main session: %s\n", stringField(resp, "sessionId"))
	case "switch":
		fmt.Fprintf(stdout, "✅ Switched active session to: %s\n", stringField(resp, "sessionId"))
	case "archive":
		fmt.Fprintf(stdout, "📦 Archived %d sessions.\n", count)
	case "unarchive":
		fmt.Fprintf(stdout, "♻️ Unarchived %d sessions.\n", count)
	}
	return nil
}
