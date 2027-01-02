package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/local"
)

func everyCron(value string) (string, error) {
	d, e := time.ParseDuration(value)
	if value == "1d" {
		d, e = 24*time.Hour, nil
	}
	if e == nil && d > 0 && d%time.Minute == 0 {
		switch {
		case d < time.Hour && time.Hour%d == 0:
			return fmt.Sprintf("*/%d * * * *", d/time.Minute), nil
		case d == time.Hour:
			return "0 * * * *", nil
		case d == 24*time.Hour:
			return "0 0 * * *", nil
		case d%time.Hour == 0 && 24*time.Hour%d == 0:
			return fmt.Sprintf("0 */%d * * *", d/time.Hour), nil
		}
	}
	return "", errors.New("Specify a cron-compatible interval")
}

func scheduleCommand(ctx context.Context, o options) (result, error) {
	invalid := errors.New("INVALID_OPTIONS: invalid schedule arguments")
	if len(o.args) == 0 {
		return nil, invalid
	}
	heartbeat := o.cmd == "heartbeat"
	agent := strings.TrimSpace(os.Getenv("BYSPACE_AGENT_ID"))
	if heartbeat && agent == "" {
		return nil, errors.New("Heartbeat commands require the current agent")
	}
	op, args := o.args[0], o.args[1:]
	if op == "ls" {
		op = "list"
	}
	req := result{"type": "schedule/" + op, "requestId": rand.Text()}
	switch op {
	case "list":
		if len(args) > 0 && (heartbeat || len(args) != 1 || args[0] != "--all") {
			return nil, invalid
		}
		return sessionCommand(ctx, o, req)
	case "inspect", "logs", "pause", "resume", "delete", "run-once", "update", "create":
		if len(args) == 0 {
			return nil, invalid
		}
		if op == "create" {
			req["prompt"] = args[0]
		} else {
			req["scheduleId"] = args[0]
		}
		args = args[1:]
	default:
		return nil, invalid
	}
	if op != "create" && op != "update" {
		if len(args) > 0 {
			return nil, invalid
		}
		return sessionCommand(ctx, o, req)
	}
	cfg := result{}
	cadence := result{"type": "cron"}
	for len(args) > 0 {
		k := args[0]
		args = args[1:]
		if heartbeat {
			switch k {
			case "--cron", "--timezone", "--name", "--prompt", "--max-runs", "--expires-in", "--no-max-runs", "--no-expires-in":
			default:
				return nil, invalid
			}
		}
		switch k {
		case "--run-now":
			if op != "create" {
				return nil, invalid
			}
			req["runOnCreate"] = true
		case "--archive-on-finish", "--no-archive-on-finish":
			cfg["archiveOnFinish"] = k == "--archive-on-finish"
		case "--no-max-runs":
			req["maxRuns"] = nil
		case "--no-expires-in":
			req["expiresAt"] = nil
		default:
			if len(args) == 0 {
				return nil, invalid
			}
			v := args[0]
			args = args[1:]
			switch k {
			case "--name":
				req["name"] = v
			case "--prompt":
				if op != "update" {
					return nil, invalid
				}
				req["prompt"] = v
			case "--max-runs":
				n, e := strconv.Atoi(v)
				if e != nil || n <= 0 {
					return nil, invalid
				}
				req["maxRuns"] = n
			case "--expires-in":
				d, e := time.ParseDuration(v)
				if e != nil || d <= 0 {
					return nil, invalid
				}
				req["expiresAt"] = time.Now().Add(d).UTC().Format(time.RFC3339Nano)
			case "--cron", "--every":
				if cadence["expression"] != nil {
					return nil, invalid
				}
				if k == "--every" {
					expr, e := everyCron(v)
					if e != nil {
						return nil, e
					}
					v = expr
				}
				cadence["expression"] = v
			case "--timezone":
				cadence["timezone"] = v
			case "--provider":
				provider, model, ok := strings.Cut(v, "/")
				cfg["provider"] = provider
				if ok {
					if model == "" || cfg["model"] != nil {
						return nil, invalid
					}
					cfg["model"] = model
				}
			case "--mode":
				cfg["modeId"] = v
			case "--model":
				if cfg["model"] != nil {
					return nil, invalid
				}
				cfg["model"] = v
			case "--thinking":
				cfg["thinkingOptionId"] = v
			case "--cwd":
				cwd, e := local.SelectedDirectory(v)
				if e != nil || v == "" {
					return nil, invalid
				}
				cfg["cwd"] = cwd
			default:
				return nil, invalid
			}
		}
	}
	if cadence["expression"] != nil {
		req["cadence"] = cadence
	} else if op == "create" || cadence["timezone"] != nil {
		return nil, invalid
	}
	if op == "create" {
		if heartbeat {
			req["target"] = result{"type": "agent", "agentId": agent}
		} else {
			if cfg["provider"] == nil {
				return nil, errors.New("MISSING_PROVIDER: Provider is required")
			}
			if cfg["cwd"] == nil {
				cwd, e := os.Getwd()
				if e != nil {
					return nil, e
				}
				cfg["cwd"] = cwd
			}
			req["target"] = result{"type": "new-agent", "config": cfg}
		}
	} else if len(cfg) > 0 {
		req["newAgentConfig"] = cfg
	}
	return sessionCommand(ctx, o, req)
}

func scheduleResponse(o options, req result, call func(result) (result, error)) (result, error) {
	matches := func(s result) bool {
		target, _ := s["target"].(result)
		if o.cmd == "heartbeat" {
			return target["type"] == "agent" && target["agentId"] == strings.TrimSpace(os.Getenv("BYSPACE_AGENT_ID"))
		}
		return target["type"] == "new-agent"
	}
	if id := req["scheduleId"]; id != nil {
		out, e := call(result{"type": "schedule/inspect", "scheduleId": id, "requestId": rand.Text()})
		if e != nil {
			return nil, e
		}
		s, _ := out["schedule"].(result)
		if !matches(s) {
			return nil, errors.New("Schedule target outside current context")
		}
	}
	out, e := call(req)
	if e != nil {
		return nil, e
	}
	if s, ok := out["schedule"].(result); ok {
		return s, nil
	}
	if list, ok := out["schedules"].([]any); ok {
		filtered := []result{}
		for _, v := range list {
			s, _ := v.(result)
			if matches(s) || len(o.args) == 2 && o.args[1] == "--all" {
				filtered = append(filtered, s)
			}
		}
		return result{"schedules": filtered}, nil
	}
	if id := out["scheduleId"]; id != nil {
		return result{"id": id, "status": "deleted"}, nil
	}
	delete(out, "requestId")
	return out, nil
}
