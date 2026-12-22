package cli

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// An agent command makes one request at a time on its own connection. A lost
// acknowledgement is ambiguous, so include the original identifiers on errors too.
type agentCommand struct {
	*flag.FlagSet
	addr      string
	json      bool
	id        string
	messageID string
	stdout    io.Writer
	result    map[string]any
}

func newAgentCommand(name string, stdout io.Writer) *agentCommand {
	c := &agentCommand{FlagSet: flag.NewFlagSet(name, flag.ContinueOnError), stdout: stdout, result: map[string]any{}}
	c.StringVar(&c.addr, "addr", "", "daemon address (default "+defaultListenAddr()+")")
	c.BoolVar(&c.json, "json", false, "print a single JSON result, including on failure")
	return c
}

func (c *agentCommand) run(args []string, budget time.Duration, action func(context.Context, *websocket.Conn) error) error {
	err := parseInterspersedChiefFlags(c.FlagSet, args)
	if errors.Is(err, flag.ErrHelp) {
		c.SetOutput(c.stdout)
		fmt.Fprintf(c.stdout, "byspace %s [options] <agent-id>", c.Name())
		if c.Name() == "send" {
			fmt.Fprint(c.stdout, " <prompt>")
		}
		fmt.Fprintln(c.stdout)
		if c.Name() == "wait" || c.Name() == "send" {
			fmt.Fprintln(c.stdout, "Waiting exits 0 only on foreground completion. Check inspect for pending requests and background work.")
		}
		c.PrintDefaults()
		return nil
	}
	if err == nil {
		c.id = c.Arg(0)
		c.result["agentId"] = c.id
		if strings.TrimSpace(c.id) == "" || (c.Name() != "send" && c.NArg() != 1) {
			err = errors.New("exactly one agent-id is required")
		}
		c.messageID = strings.TrimSpace(c.messageID)
		if flagWasSet(c.FlagSet, "message-id") && c.messageID == "" {
			err = errors.New("--message-id cannot be empty")
		}
	}
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), budget)
		defer cancel()
		var ws *websocket.Conn
		dialCtx, stopDial := context.WithTimeout(ctx, 10*time.Second)
		ws, err = dialDaemonWS(dialCtx, c.addr)
		stopDial()
		if err == nil {
			defer ws.CloseNow()
			err = action(ctx, ws)
		}
	}
	if c.json {
		if c.messageID != "" {
			c.result["messageId"] = c.messageID
		}
		if err != nil {
			c.result["error"] = err.Error()
		}
		if e := json.NewEncoder(c.stdout).Encode(c.result); e != nil {
			return e
		}
	}
	return err
}

func (c *agentCommand) request(ctx context.Context, ws *websocket.Conn, request map[string]any, response string) (map[string]any, error) {
	request["agentId"] = c.id
	request["requestId"] = "cli_" + c.Name()
	if err := sendSessionReq(ctx, ws, request); err != nil {
		return nil, err
	}
	resp, err := waitSessionResp(ctx, ws, response, "")
	if err != nil {
		return nil, err
	}
	if problem, _ := resp["error"].(string); problem != "" {
		return resp, errors.New(problem)
	}
	return resp, nil
}

func (c *agentCommand) snapshot(ctx context.Context, ws *websocket.Conn) (map[string]any, error) {
	resp, err := c.request(ctx, ws, map[string]any{"type": "fetch_agent_request", "includeInputs": c.Name() == "inspect"}, "fetch_agent_response")
	if err != nil {
		return nil, err
	}
	agent, _ := resp["agent"].(map[string]any)
	if agent["id"] != c.id {
		return nil, fmt.Errorf("agent %q not found", c.id)
	}
	agent["turnId"] = resp["turnId"]
	agent["state"] = resp["state"]
	if c.Name() == "inspect" {
		agent["recentInputs"] = resp["recentInputs"]
	}

	return agent, nil
}

func runAgentDetach(args []string, stdout io.Writer) error {
	c := newAgentCommand("detach", stdout)
	return c.run(args, 10*time.Second, func(ctx context.Context, ws *websocket.Conn) error {
		result, err := c.request(ctx, ws, map[string]any{"type": "agent.detach.request"}, "agent.detach.response")
		if err != nil {
			return err
		}
		if result["accepted"] != true || result["agentId"] != c.id {
			return fmt.Errorf("detach %s was not confirmed", c.id)
		}
		c.result["detached"] = true
		if !c.json {
			fmt.Fprintf(stdout, "detached %s\n", c.id)
		}
		return nil
	})
}

func runAgentResolveHandoff(args []string, stdout io.Writer) error {
	c := newAgentCommand("resolve-handoff", stdout)
	continueWithoutResend := c.Bool("continue-without-resending-context", false, "acknowledge the uncertain handoff and continue without resending prior private context")
	expectedAttempt := c.String("attempt-id", "", "only resolve this recorded handoff attempt")
	return c.run(args, 10*time.Second, func(ctx context.Context, ws *websocket.Conn) error {
		if !*continueWithoutResend {
			return errors.New("explicit confirmation is required: pass --continue-without-resending-context after reviewing the native conversation; native work may already have occurred and prior private context will not be resent")
		}
		agent, err := c.snapshot(ctx, ws)
		if err != nil {
			return err
		}
		recovery, _ := agent["handoffRecovery"].(map[string]any)
		if recovery == nil {
			return fmt.Errorf("agent %s has no uncertain provider handoff", c.id)
		}
		attemptID, _ := recovery["attemptId"].(string)
		provider, _ := recovery["provider"].(string)
		if provider == "" {
			provider, _ = agent["provider"].(string)
		}
		sessionID, _ := recovery["sessionId"].(string)
		if sessionID == "" {
			if persistence, ok := agent["persistence"].(map[string]any); ok {
				sessionID, _ = persistence["sessionId"].(string)
			}
		}
		if attemptID == "" || provider == "" || sessionID == "" {
			return errors.New("agent handoff recovery identity is incomplete")
		}
		if *expectedAttempt != "" && *expectedAttempt != attemptID {
			return fmt.Errorf("handoff attempt changed: expected %s but current attempt is %s", *expectedAttempt, attemptID)
		}
		result, err := c.request(ctx, ws, map[string]any{
			"type":              "agent.handoff.resolve.request",
			"expectedProvider":  provider,
			"expectedSessionId": sessionID,
			"expectedAttemptId": attemptID,
			"resolution":        "continue_without_resending_context",
		}, "agent.handoff.resolve.response")
		if err != nil {
			return err
		}
		if result["accepted"] != true {
			return errors.New("handoff resolution was not confirmed")
		}
		c.result["resolved"] = true
		if !c.json {
			fmt.Fprintf(stdout, "continued %s without resending prior private context\n", c.id)
		}
		return nil
	})
}

func runAgentStop(args []string, stdout io.Writer) error {
	c := newAgentCommand("stop", stdout)
	return c.run(args, 30*time.Second, func(ctx context.Context, ws *websocket.Conn) error {
		if _, err := c.snapshot(ctx, ws); err != nil {
			return err
		}
		if _, err := c.request(ctx, ws, map[string]any{"type": "cancel_agent_request"}, "cancel_agent_response"); err != nil {
			return err
		}
		c.result["state"] = "stop_requested"
		c.result["background"] = "unknown"
		if !c.json {
			fmt.Fprintf(stdout, "stop requested for %s\n", c.id)
		}
		return nil
	})
}

// The provider's roster only covers its own tasks. Even an empty list says
// nothing about independent processes or work delegated to another agent.
func (c *agentCommand) readBackground(ctx context.Context, ws *websocket.Conn) {
	c.result["background"] = "unknown"
	resp, err := c.request(ctx, ws, map[string]any{"type": "agent.pi.manage_background_terminal.request"}, "agent.pi.manage_background_terminal.response")
	if err != nil {
		c.result["backgroundError"] = err.Error()
		return
	}
	tasks, ok := resp["tasks"].([]any)
	if !ok {
		return
	}
	c.result["backgroundTasks"] = tasks
	c.result["background"] = "none_reported"
	for _, raw := range tasks {
		task, _ := raw.(map[string]any)
		if task["status"] == "running" {
			c.result["background"] = "running"
			break
		}
	}
}

func runAgentInspect(args []string, stdout io.Writer) error {
	c := newAgentCommand("inspect", stdout)
	c.StringVar(&c.messageID, "message-id", "", "check delivery of a prior send")
	return c.run(args, 10*time.Second, func(ctx context.Context, ws *websocket.Conn) error {
		agent, err := c.snapshot(ctx, ws)
		if err != nil {
			return err
		}
		c.result = agent
		c.result["agentId"] = c.id
		if c.messageID != "" {
			resp, err := c.request(ctx, ws, map[string]any{"type": "agent.message.get_delivery.request", "messageId": c.messageID}, "agent.message.get_delivery.response")
			if err != nil {
				return err
			}
			c.result["messageId"] = c.messageID
			c.result["delivery"] = resp["status"]
		}
		c.readBackground(ctx, ws)
		if !c.json {
			b, err := json.MarshalIndent(c.result, "", "  ")
			if err != nil {
				return err
			}
			fmt.Fprintln(stdout, string(b))
		}
		return nil
	})
}

func runWait(args []string, stdout io.Writer) error {
	c := newAgentCommand("wait", stdout)
	c.StringVar(&c.messageID, "message-id", "", "wait for this submitted message")
	turnID := c.String("turn-id", "", "wait for this turn instead of the latest")
	ms := c.Int("timeout", 30000, "timeout in milliseconds")
	return c.run(args, 24*time.Hour, func(ctx context.Context, ws *websocket.Conn) error {
		if *ms <= 0 {
			return errors.New("--timeout must be positive")
		}
		if flagWasSet(c.FlagSet, "turn-id") && (strings.TrimSpace(*turnID) == "" || c.messageID != "") {
			return errors.New("provide one message or turn id")
		}
		return c.wait(ctx, ws, *turnID, *ms)
	})
}

func (c *agentCommand) wait(ctx context.Context, ws *websocket.Conn, turnID string, ms int) error {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond+5*time.Second)
	defer cancel()
	c.result["background"] = "unknown"
	c.result["state"] = "unknown"
	target := map[string]string{"turnId": turnID, "messageId": c.messageID}
	resp, err := c.request(ctx, ws, map[string]any{"type": "wait_for_finish_request", "turn": target, "timeoutMs": ms}, "wait_for_finish_response")
	if resp == nil {
		return err
	}
	for k, v := range resp {
		c.result[k] = v
	}
	if !c.json && c.Name() == "wait" {
		encoder := json.NewEncoder(c.stdout)
		encoder.SetIndent("", "  ")
		if e := encoder.Encode(resp); e != nil {
			return e
		}
	}
	if err != nil {
		return err
	}
	if resp["state"] != "completed" {
		return fmt.Errorf("turn %v", resp["state"])
	}
	if !c.json && c.Name() == "send" {
		text, _ := resp["lastMessage"].(string)
		if text == "" {
			text = c.id
		}
		fmt.Fprintln(c.stdout, text)
	}
	return nil
}

func runAgentSend(args []string, stdout io.Writer) error {
	c := newAgentCommand("send", stdout)
	c.StringVar(&c.messageID, "message-id", "", "stable id for delivery checks and identical retries (default generated)")
	ms := c.Int("timeout", 300000, "--wait timeout in milliseconds")
	wait := c.Bool("wait", false, "wait for this turn")
	noWait := c.Bool("no-wait", false, "do not wait even if a wait was requested")
	promptFlag := c.String("prompt", "", "message text instead of the positional argument")
	promptFile := c.String("prompt-file", "", "read the message from a file (or - for stdin)")
	var images multiFlag
	c.Var(&images, "image", "image file to attach (repeatable)")
	return c.run(args, 24*time.Hour, func(ctx context.Context, ws *websocket.Conn) error {
		if *ms <= 0 {
			return errors.New("--timeout must be positive")
		}
		prompt, _, err := readPromptText(c.Args(), *promptFlag, *promptFile)
		if err != nil {
			return err
		}
		if strings.TrimSpace(prompt) == "" {
			return errors.New("message text is required")
		}
		var blocks []any
		for _, path := range images {
			data, mime, err := readImageForPrompt(path)
			if err != nil {
				return err
			}
			blocks = append(blocks, map[string]any{"data": data, "mimeType": mime})
		}
		if _, err := c.snapshot(ctx, ws); err != nil {
			return err
		}
		if c.messageID == "" {
			c.messageID = rand.Text()
		}
		req := map[string]any{"type": "send_agent_message_request", "text": prompt, "messageId": c.messageID}
		if len(blocks) > 0 {
			req["images"] = blocks
		}
		sendCtx, stopSend := context.WithTimeout(ctx, 5*time.Minute)
		resp, err := c.request(sendCtx, ws, req, "send_agent_message_response")
		stopSend()
		if err != nil || resp["accepted"] != true {
			c.result["delivery"] = "unknown"
			if err == nil {
				err = errors.New("message was not accepted")
			}
			return fmt.Errorf("%w (check with byspace inspect --message-id %s %s)", err, c.messageID, c.id)
		}
		c.result["delivery"] = "accepted"
		if *wait && !*noWait {
			return c.wait(ctx, ws, "", *ms)
		}
		if !c.json {
			fmt.Fprintln(stdout, c.id)
		}
		return nil
	})
}
