package daemon

import (
	"encoding/json"
	"strings"

	"github.com/ByteTrue/byspace/internal/config"
)

func validEntries(v any, required []string, optional []string) bool {
	entries, ok := v.([]any)
	if !ok {
		return false
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		row := object(entry)
		for _, key := range required {
			if strings.TrimSpace(str(row[key])) == "" {
				return false
			}
		}
		for _, key := range optional {
			if val, exists := row[key]; exists {
				if _, ok := val.(string); !ok {
					return false
				}
			}
		}
		if id := str(row["id"]); id != "" {
			if seen[id] {
				return false
			}
			seen[id] = true
		}
	}
	return true
}

func validTerminalProfiles(v any) bool {
	if !validEntries(v, []string{"id", "name", "command"}, []string{"icon"}) {
		return false
	}
	for _, entry := range v.([]any) {
		raw, present := object(entry)["args"]
		if !present {
			continue
		}
		args, ok := raw.([]any)
		if !ok {
			return false
		}
		for _, arg := range args {
			if _, ok := arg.(string); !ok {
				return false
			}
		}
	}
	return true
}

func (a *access) agentPreferences(patch result) (result, error) {
	fields := result{}
	for k, v := range patch {
		path := "daemon." + k
		switch k {
		case "usage":
			// Only toggle checks for existing sources. Source grants are not preferences.
			usage := object(v)
			enabled, ok := usage["enabled"].(bool)
			if !ok || len(usage) != 1 {
				return nil, invalid
			}
			fields["daemon.usage.enabled"] = enabled
			continue
		case "features":
			if err := a.speechFields(fields, object(v)); err != nil {
				return nil, err
			}
			continue
		case "tools":
			if object(v) == nil {
				return nil, invalid
			}
			for field, val := range object(v) {
				switch field {
				case "enabled":
					if _, ok := val.(bool); !ok {
						return nil, invalid
					}
					fields[path+".enabled"] = val
				case "groups":
					if object(val) == nil {
						return nil, invalid
					}
					for group, enabled := range object(val) {
						switch group {
						case "orchestration", "schedules", "browser", "changeRequests":
						default:
							return nil, invalid
						}
						if _, ok := enabled.(bool); !ok {
							return nil, invalid
						}
						fields[path+".groups."+group] = enabled
					}
				default:
					return nil, invalid
				}
			}
			continue
		case "terminalProfiles":
			if !validTerminalProfiles(v) {
				return nil, invalid
			}
		case "agentProfiles":
			if !validEntries(v, []string{"id", "name", "provider"}, []string{"modeId", "model", "thinkingOptionId", "systemPrompt", "notes", "icon", "color"}) {
				return nil, invalid
			}
		case "appendSystemPrompt", "resumePrompt":
			if k == "resumePrompt" {
				path = "agents.resumePrompt"
			}
			if _, ok := v.(string); !ok {
				return nil, invalid
			}
		case "autoArchiveAfterMerge", "resumeOnStartup", "idleRuntimeCleanup", "defaultSystemPrompt":
			if _, ok := v.(bool); !ok {
				return nil, invalid
			}
			if k != "defaultSystemPrompt" && k != "autoArchiveAfterMerge" {
				path = "agents." + k
			}
		case "metadataGeneration":
			if object(v) == nil {
				return nil, invalid
			}
			for field, val := range object(v) {
				switch field {
				case "providers":
					if !validEntries(val, []string{"provider"}, []string{"model", "thinkingOptionId"}) {
						return nil, invalid
					}
				case "instructions":
					if _, ok := val.(string); !ok {
						return nil, invalid
					}
					val = strings.TrimSpace(str(val))
				default:
					return nil, invalid
				}
				fields["agents.metadataGeneration."+field] = val
			}
			continue
		default:
			return nil, invalid
		}
		fields[path] = v
	}
	if err := a.savePreferences(fields); err != nil {
		return nil, err
	}
	if _, changed := fields["daemon.usage.enabled"]; changed {
		a.configureUsage(a.relay.live)
	}
	return result{"config": a.clientSettings}, nil
}

// Apply only the edited paths. Other changes on disk await an explicit reload.
func (a *access) savePreferences(fields result) error {
	live := a.relay.live
	b, err := json.Marshal(live.Current)
	if err != nil {
		return err
	}
	var next config.Document
	if err = json.Unmarshal(b, &next); err != nil {
		return err
	}
	apply := func(doc config.Document) error {
		for path, value := range fields {
			if _, locked := live.Overrides[path]; locked {
				return invalid
			}
			if err := doc.Set(path, value, value == nil); err != nil {
				return err
			}
		}
		return nil
	}
	if err = apply(next); err != nil {
		return err
	}
	if err = config.Edit(a.home, apply); err != nil {
		return err
	}
	live.Current = next
	a.settings(live.ClientSettings())
	return nil
}
