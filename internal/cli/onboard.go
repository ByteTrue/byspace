package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ByteTrue/byspace/internal/config"
	"github.com/ByteTrue/byspace/internal/daemon"
)

func onboard(ctx context.Context, o options, stdout io.Writer) (result, error) {
	if o.setup["--port"] != "" && o.setup["--listen"] != "" {
		return nil, errors.New("INVALID_OPTIONS: cannot use --port and --listen together")
	}
	settings := map[string]any{}
	for flag, v := range o.setup {
		switch flag {
		case "--port":
			settings["daemon.listen"] = "127.0.0.1:" + v
		case "--listen":
			settings["daemon.listen"] = v
		case "--relay", "--no-relay":
			settings["daemon.relay.enabled"] = flag == "--relay"
		case "--no-mcp":
			settings["daemon.mcp.enabled"] = false
		case "--hostnames", "--allowed-hosts":
			if v == "true" {
				settings["daemon.hostnames"] = true
			} else {
				settings["daemon.hostnames"] = config.Split(v)
			}
		case "--voice":
			if v != "ask" && v != "enable" && v != "disable" {
				return nil, errors.New("INVALID_OPTIONS: --voice requires ask, enable or disable")
			}
		}
	}
	d, err := config.Read(o.home)
	if err != nil {
		return nil, err
	}
	voice := o.setup["--voice"]
	if voice == "" || voice == "ask" {
		_, dict := d.Get("features.dictation.enabled")
		_, talk := d.Get("features.voiceMode.enabled")
		if stat, err := os.Stdin.Stat(); !dict && !talk && !o.json && err == nil && stat.Mode()&os.ModeCharDevice != 0 {
			fmt.Fprint(stdout, "Enable voice features? [y/N] ")
			answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			voice = "disable"
			if strings.EqualFold(strings.TrimSpace(answer), "y") || strings.EqualFold(strings.TrimSpace(answer), "yes") {
				voice = "enable"
			}
		}
	}
	if voice == "enable" || voice == "disable" {
		settings["features.dictation.enabled"] = voice == "enable"
		settings["features.voiceMode.enabled"] = voice == "enable"
	}
	if err := config.Edit(o.home, func(d config.Document) error {
		for field, v := range settings {
			if err := d.Set(field, v, false); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	data, err := daemon.Start(ctx, o.home)
	if err != nil {
		return nil, err
	}
	if data["action"] == "already_running" {
		changes, err := daemon.Reload(ctx, o.home, false)
		if err != nil {
			return nil, err
		}
		data["reload"] = changes
	}
	return data, nil
}
