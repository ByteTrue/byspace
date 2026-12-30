package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/store"
)

// The start-at-login registration, from the command line.
//
// Installing the service and turning start at login on are the same registration, so these verbs
// are doors onto the daemon's preference and not a second way to register anything: they ask the
// daemon that owns the home, through the one configuration channel every door writes, and render
// what it answers.

// runLoginRegistration turns a home's start-at-login registration on or off.
//
// With no daemon running for the home there is nobody to ask, so the registration is applied
// directly and the preference is stored in the home's configuration - which is what the daemon
// reads, and applies again, the next time it starts.
func runLoginRegistration(enable bool, args []string, stdout io.Writer) error {
	verb := "uninstall-service"
	action := "uninstalled"
	if enable {
		verb, action = "install-service", "installed"
	}
	fs := flag.NewFlagSet("daemon "+verb, flag.ContinueOnError)
	homeDir := fs.String("home", "", "byspace home directory")
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	// install-service used to take --listen for the address it baked into the unit. A registration
	// bakes no address, so the flag now names the daemon to ask, like --addr.
	fs.StringVar(addr, "listen", "", "alias for --addr")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	resolvedHome, err := home.Resolve(*homeDir)
	if err != nil {
		return err
	}

	startAtLogin := any(enable)
	if controlAddr, _ := runningDaemonAddr(*addr, resolvedHome); controlAddr != "" {
		config, askErr := setStartAtLoginThroughDaemon(controlAddr, enable)
		if askErr != nil {
			return askErr
		}
		if answered, isBool := config["startAtLogin"].(bool); isBool {
			startAtLogin = answered
		}
	} else {
		if err := store.New(resolvedHome).SaveWithLogin(map[string]any{"startAtLogin": enable}, func(enabled bool, persist func() error) error {
			return daemon.SetLoginRegistration(resolvedHome, enabled, persist)
		}); err != nil {
			return err
		}
	}

	if *asJSON {
		return writeJSON(stdout, map[string]any{"action": action, "startAtLogin": startAtLogin})
	}
	if enable {
		fmt.Fprintln(stdout, "login registration installed — the daemon starts at login")
		return nil
	}
	fmt.Fprintln(stdout, "login registration removed")
	return nil
}

// runLoginRegistrationStatus renders what the machine does for a home at login.
func runLoginRegistrationStatus(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("daemon service-status", flag.ContinueOnError)
	homeDir := fs.String("home", "", "byspace home directory")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	resolvedHome, err := home.Resolve(*homeDir)
	if err != nil {
		return err
	}
	entry, err := daemon.DescribeLoginRegistration(resolvedHome)
	if err != nil {
		return err
	}

	if *asJSON {
		return writeJSON(stdout, map[string]any{
			"registered": entry.State == daemon.LoginRegistered,
			"state":      string(entry.State),
			"label":      entry.Label,
			"location":   entry.Location,
		})
	}
	switch entry.State {
	case daemon.LoginRegistered:
		fmt.Fprintf(stdout, "login registration: registered  entry=%s  location=%s\n", entry.Label, entry.Location)
	case daemon.LoginSwitchedOff:
		fmt.Fprintf(stdout, "login registration: registered but switched off in the system's startup settings  entry=%s  location=%s\n",
			entry.Label, entry.Location)
	default:
		fmt.Fprintf(stdout, "login registration: not registered  entry=%s\n", entry.Label)
	}
	return nil
}

// setStartAtLoginThroughDaemon asks the daemon on addr to set its start-at-login preference, and
// returns the configuration it answers with.
func setStartAtLoginThroughDaemon(addr string, enabled bool) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ws, err := dialDaemonWSAt(ctx, addr)
	if err != nil {
		return nil, err
	}
	defer ws.CloseNow()
	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "daemon.config.set.request",
		"requestId": "cli_login_registration_1",
		"config":    map[string]any{"startAtLogin": enabled},
	}); err != nil {
		return nil, err
	}
	payload, err := waitSessionResp(ctx, ws, "daemon.config.set.response", "")
	if err != nil {
		return nil, err
	}
	if msg, ok := payload["error"].(string); ok && strings.TrimSpace(msg) != "" {
		return nil, errors.New(msg)
	}
	config, _ := payload["config"].(map[string]any)
	return config, nil
}
