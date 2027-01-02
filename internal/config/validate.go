package config

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

func Address(raw string) (string, error) {
	addr := strings.TrimSpace(raw)
	if _, err := strconv.ParseUint(addr, 10, 16); err == nil {
		return "127.0.0.1:" + addr, nil
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", errors.New("daemon.listen must be a port or host:port")
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return "", errors.New("invalid port in daemon.listen")
	}
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port), nil
}

func (d Document) validate() error {
	if version, ok := d.Get("version"); ok && version != float64(1) {
		return errors.New("expected config version 1")
	}
	for _, key := range []string{"daemon", "daemon.auth", "daemon.cors", "daemon.relay", "daemon.mcp", "features", "features.webUi", "features.voiceMode", "features.dictation", "plugins"} {
		if v, ok := d.Get(key); ok {
			if _, ok := v.(map[string]any); !ok {
				return fmt.Errorf("%s must be an object", key)
			}
		}
	}
	for _, key := range []string{"daemon.relay.enabled", "daemon.relay.requireProtectedSecurity", "daemon.relay.useTls", "daemon.relay.publicUseTls", "daemon.mcp.enabled", "features.webUi.enabled", "features.voiceMode.enabled", "features.dictation.enabled", "agents.resumeOnStartup", "agents.idleRuntimeCleanup", "pluginsEnabled"} {
		if v, ok := d.Get(key); ok {
			if _, ok := v.(bool); !ok {
				return fmt.Errorf("%s must be a boolean", key)
			}
		}
	}
	for _, key := range []string{"daemon.relay.endpoint", "daemon.relay.publicEndpoint"} {
		if raw, ok := d.Get(key); ok {
			addr, _ := raw.(string)
			if _, _, err := RelayEndpoint(addr); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
		}
	}
	if v, ok := d.Get("agents.resumePrompt"); ok {
		if _, ok := v.(string); !ok {
			return errors.New("agents.resumePrompt must be a string")
		}
	}
	if raw, ok := d.Get("daemon.auth.password"); ok {
		hash, _ := raw.(string)
		if _, err := bcrypt.Cost([]byte(hash)); err != nil {
			return errors.New("invalid daemon.auth.password; use daemon set-password")
		}
	}
	if v, ok := d.Get("daemon.listen"); ok {
		address, ok := v.(string)
		if !ok {
			return errors.New("daemon.listen must be a string")
		}
		if _, err := listeners(address); err != nil {
			return err
		}
	}
	for _, key := range []string{"daemon.hostnames", "daemon.allowedHosts", "daemon.trustedProxies", "daemon.cors.allowedOrigins"} {
		v, ok := d.Get(key)
		if !ok || v == true && key != "daemon.cors.allowedOrigins" {
			continue
		}
		switch entries := v.(type) {
		case []string:
		case []any:
			for _, e := range entries {
				if _, ok := e.(string); !ok {
					return fmt.Errorf("%s must contain only strings", key)
				}
			}
		default:
			return fmt.Errorf("invalid %s list", key)
		}
	}
	for _, key := range []string{"daemon.terminalProfiles", "daemon.agentProfiles"} {
		if v, ok := d.Get(key); ok {
			list, ok := v.([]any)
			if !ok {
				return fmt.Errorf("%s must be a list", key)
			}
			for _, p := range list {
				if _, ok := p.(map[string]any); !ok {
					return fmt.Errorf("%s requires object entries", key)
				}
			}
		}
	}
	return nil
}

func (d Document) runnable() error {
	plugins, _ := d["plugins"].(map[string]any)
	for id, v := range plugins {
		entry, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("invalid plugins.%s", id)
		}
		if entry["enabled"] != false && entry["required"] == true {
			return fmt.Errorf("required plugin %q cannot run in BySpace; review plugins.%s in config.json", id, id)
		}
	}
	return nil
}

func listeners(listen string) ([]string, error) {
	out := []string{}
	for i, part := range strings.Split(listen, ",") {
		address, err := Address(part)
		if err != nil {
			return nil, err
		}
		if i > 0 {
			_, port, _ := net.SplitHostPort(address)
			if !strings.Contains(part, ":") || port == "0" {
				return nil, errors.New("daemon.listen requires a non-zero port for additional addresses")
			}
		}
		if !slices.Contains(out, address) {
			out = append(out, address)
		}
	}
	return out, nil
}
