package mcphub

import (
	"fmt"
	"strings"
)

// Custom request headers count as secrets: vendors behind gateways take keys in them (an
// "api-key" or "Authorization" header), so the settings page sees only which names are set.

// HeaderStates reports each stored header by name, without its value.
func HeaderStates(headers map[string]string) map[string]SecretState {
	states := make(map[string]SecretState, len(headers))
	for name := range headers {
		states[name] = SecretState{Set: true}
	}
	return states
}

// applyHeaders replaces a header set from the settings page. intents is the whole new set: a
// name left out is dropped, "keep" keeps a stored value, "replace" sets a new one, and "clear"
// drops the header.
func applyHeaders(current map[string]string, intents map[string]SecretIntent, label string) (map[string]string, error) {
	headers := make(map[string]string, len(intents))
	for name, intent := range intents {
		if strings.TrimSpace(name) == "" || strings.ContainsAny(name, " \t\r\n:") {
			return nil, fmt.Errorf("%s: invalid header name %q", label, name)
		}
		stored, ok := current[name]
		if intent.Action == SecretKeep && !ok {
			return nil, fmt.Errorf("%s: header %s has no stored value to keep", label, name)
		}
		value, err := applySecret(stored, intent, label+" header "+name)
		if err != nil {
			return nil, err
		}
		if value != "" {
			headers[name] = value
		}
	}
	return headers, nil
}
