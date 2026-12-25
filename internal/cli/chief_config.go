package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

// chiefSettingKind is how a Chief setting's value crosses the wire.
type chiefSettingKind int

const (
	chiefSettingString chiefSettingKind = iota
	chiefSettingBool
	chiefSettingInt
)

// chiefSetting is one Chief setting this CLI may read or write.
//
// The daemon's config merge ignores keys it does not know, so a typo written straight to the
// config would look like it worked and change nothing. The CLI therefore owns the list and refuses
// anything outside it before a request leaves the process.
type chiefSetting struct {
	key   string
	kind  chiefSettingKind
	value func(chief.Config) any
}

// chiefSettings is every settable Chief setting, in the order `config get` prints them.
func chiefSettings() []chiefSetting {
	return []chiefSetting{
		{"model", chiefSettingString, func(c chief.Config) any { return c.Model }},
		{"thinkingOptionId", chiefSettingString, func(c chief.Config) any { return c.Thinking }},
		{"modeId", chiefSettingString, func(c chief.Config) any { return c.Mode }},
		{"timezone", chiefSettingString, func(c chief.Config) any { return c.Timezone }},
		{"timezoneMode", chiefSettingString, func(c chief.Config) any { return c.TimezoneMode }},
		{"sessionTtlMinutes", chiefSettingInt, func(c chief.Config) any { return c.SessionTTLMinutes }},
		{"heartbeat.enabled", chiefSettingBool, func(c chief.Config) any { return c.Heartbeat.Enabled }},
		{"heartbeat.intervalMins", chiefSettingInt, func(c chief.Config) any { return c.Heartbeat.IntervalMins }},
		{"dream.enabled", chiefSettingBool, func(c chief.Config) any { return c.Dream.Enabled }},
		{"dream.intervalHours", chiefSettingInt, func(c chief.Config) any { return c.Dream.IntervalHours }},
		{"dream.cron", chiefSettingString, func(c chief.Config) any { return c.Dream.Cron }},
		{"dream.modelOverride", chiefSettingString, func(c chief.Config) any { return c.Dream.ModelOverride }},
	}
}

func chiefSettingKeys() []string {
	keys := make([]string, 0, len(chiefSettings()))
	for _, setting := range chiefSettings() {
		keys = append(keys, setting.key)
	}
	return keys
}

func lookupChiefSetting(key string) (chiefSetting, bool) {
	for _, setting := range chiefSettings() {
		if setting.key == key {
			return setting, true
		}
	}
	return chiefSetting{}, false
}

func runChiefConfigCmd(args []string, stdout io.Writer) error {
	sub := "get"
	var rest []string
	if len(args) > 0 {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}
	switch sub {
	case "get":
		return runChiefConfigGetCmd(rest, stdout)
	case "set":
		return runChiefConfigSetCmd(rest, stdout)
	default:
		return fmt.Errorf("unknown chief config subcommand %q (expected get|set)", sub)
	}
}

// runChiefConfigGetCmd prints the effective Chief settings: the home's daemon config laid over the
// defaults. It reads the config file, so it answers without a running daemon. Only the keys in
// chiefSettings are printed — the rest of the Chief block carries credentials.
func runChiefConfigGetCmd(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("chief config get", flag.ContinueOnError)
	homeFlag := fs.String("home", "", "BySpace home directory")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseInterspersedChiefFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, chiefUsageText)
			return nil
		}
		return err
	}
	positional := fs.Args()
	if len(positional) > 1 {
		return fmt.Errorf("chief config get takes at most one key (got %d)", len(positional))
	}
	key := ""
	if len(positional) == 1 {
		key = strings.TrimSpace(positional[0])
	}

	cfg := chief.ParseConfigAny(store.New(resolveChiefHome(*homeFlag)).LoadDaemonConfig()["chief"])
	if key != "" {
		setting, ok := lookupChiefSetting(key)
		if !ok {
			return fmt.Errorf("unknown chief setting %q (known: %s)", key, strings.Join(chiefSettingKeys(), ", "))
		}
		if *asJSON {
			return writeJSON(stdout, setting.value(cfg))
		}
		fmt.Fprintln(stdout, formatChiefSettingValue(setting.value(cfg)))
		return nil
	}

	if *asJSON {
		return writeJSON(stdout, chiefSettingsJSON(cfg))
	}
	for _, setting := range chiefSettings() {
		fmt.Fprintf(stdout, "%s: %s\n", setting.key, formatChiefSettingValue(setting.value(cfg)))
	}
	return nil
}

// runChiefConfigSetCmd changes one Chief setting through the daemon, so the daemon's validation and
// reload apply and the running Chief picks the change up. A rejected value is reported exactly as
// the daemon put it.
func runChiefConfigSetCmd(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("chief config set", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseInterspersedChiefFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, chiefUsageText)
			return nil
		}
		return err
	}
	positional := fs.Args()
	if len(positional) != 2 {
		return errors.New("usage: byspace chief config set <key> <value>")
	}
	key, raw := strings.TrimSpace(positional[0]), positional[1]

	setting, ok := lookupChiefSetting(key)
	if !ok {
		return fmt.Errorf("unknown chief setting %q (known: %s)", key, strings.Join(chiefSettingKeys(), ", "))
	}
	value, err := parseChiefSettingValue(setting, raw)
	if err != nil {
		return err
	}

	req := map[string]any{
		"type":      "set_daemon_config_request",
		"requestId": "cli_chief_config_set",
		"config":    map[string]any{"chief": nestChiefSetting(key, value)},
	}
	resp, err := doChiefRPC(*addr, chiefWriteTimeout, req, "set_daemon_config_response")
	if err != nil {
		return fmt.Errorf("could not reach the BySpace daemon to change %s: %w", key, err)
	}
	if providerErr := providerValidationMessage(resp["providerError"]); providerErr != "" {
		return errors.New(providerErr)
	}
	if errMsg, _ := resp["error"].(string); strings.TrimSpace(errMsg) != "" {
		return errors.New(strings.TrimSpace(errMsg))
	}
	if *asJSON {
		// The daemon's response carries its whole config view, Telegram token included; the JSON
		// output is the change and nothing else.
		return writeJSON(stdout, map[string]any{"key": key, "value": value})
	}
	fmt.Fprintf(stdout, "✓ chief.%s = %s\n", key, formatChiefSettingValue(value))
	return nil
}

// parseChiefSettingValue types the value locally. Whether the value is acceptable is the daemon's
// call, and its message is what the caller sees.
func parseChiefSettingValue(setting chiefSetting, raw string) (any, error) {
	trimmed := strings.TrimSpace(raw)
	switch setting.kind {
	case chiefSettingBool:
		switch strings.ToLower(trimmed) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		return nil, fmt.Errorf("%s expects true or false, got %q", setting.key, raw)
	case chiefSettingInt:
		n, err := strconv.Atoi(trimmed)
		if err != nil {
			return nil, fmt.Errorf("%s expects a whole number, got %q", setting.key, raw)
		}
		return n, nil
	default:
		return trimmed, nil
	}
}

// nestChiefSetting turns "dream.cron" into {"dream": {"cron": value}}.
func nestChiefSetting(key string, value any) map[string]any {
	parts := strings.Split(key, ".")
	out := map[string]any{}
	cursor := out
	for _, part := range parts[:len(parts)-1] {
		next := map[string]any{}
		cursor[part] = next
		cursor = next
	}
	cursor[parts[len(parts)-1]] = value
	return out
}

// chiefSettingsJSON is the settings as nested JSON, matching the shape the daemon config stores
// them in.
func chiefSettingsJSON(cfg chief.Config) map[string]any {
	out := map[string]any{}
	for _, setting := range chiefSettings() {
		parts := strings.Split(setting.key, ".")
		cursor := out
		for _, part := range parts[:len(parts)-1] {
			next, ok := cursor[part].(map[string]any)
			if !ok {
				next = map[string]any{}
				cursor[part] = next
			}
			cursor = next
		}
		cursor[parts[len(parts)-1]] = setting.value(cfg)
	}
	return out
}

func formatChiefSettingValue(value any) string {
	switch v := value.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return "(unset)"
		}
		return v
	case bool:
		return strconv.FormatBool(v)
	case int:
		return strconv.Itoa(v)
	default:
		return fmt.Sprint(v)
	}
}
