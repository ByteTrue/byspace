package daemon

import (
	"errors"
	"slices"
	"time"
)

// v2 exposes a location-scoped snapshot. Wait for the initial plugin list
// before reading models, since the first snapshot can otherwise be empty.
func (o *openCodeConnection) v2Catalog(out toolCatalog) (toolCatalog, bool, error) {
	var plugins struct{ Data []result }
	if err := o.call("/api/plugin", nil, &plugins); err != nil || plugins.Data == nil {
		return out, false, nil
	}
	for len(plugins.Data) == 0 {
		select {
		case <-o.ctx.Done():
			return out, true, o.ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
		if err := o.call("/api/plugin", nil, &plugins); err != nil {
			return out, true, err
		}
	}
	get := func(path string) ([]result, error) {
		var reply struct{ Data []result }
		if err := o.call(path, nil, &reply); err != nil {
			return nil, err
		}
		if reply.Data == nil {
			return nil, errors.New("Invalid OpenCode snapshot")
		}
		return reply.Data, nil
	}
	providers, err := get("/api/provider")
	if err != nil {
		return out, true, err
	}
	if len(providers) == 0 {
		out.failure = "OpenCode reports no connected providers. Check the provider configuration in this host's OpenCode profile."
		return out, true, nil
	}
	models, err := get("/api/model")
	if err != nil {
		return out, true, err
	}
	for _, m := range models {
		provider, id := str(m["providerID"]), str(m["id"])
		if m["enabled"] != true || provider == "" || id == "" {
			continue
		}
		caps := object(m["capabilities"])
		meta := result{"modelId": id, "providerId": provider, "supportsAttachments": slices.Contains(array(caps["input"]), any("image")), "supportsToolCall": caps["tools"] == true}
		item := result{"id": provider + "/" + id, "label": m["name"], "metadata": meta}
		if limit, ok := object(m["limit"])["context"].(float64); ok && limit > 0 {
			item["contextWindowMaxTokens"], meta["contextWindowMaxTokens"] = limit, limit
		}
		if variants := array(m["variants"]); len(variants) > 0 {
			choices := []result{{"id": "default", "label": "Default", "isDefault": true}}
			for _, v := range variants {
				if key := str(object(v)["id"]); key != "" && key != "default" {
					choices = append(choices, result{"id": key, "label": key})
				}
			}
			item["thinkingOptions"], item["defaultThinkingOptionId"] = choices, "default"
		}
		out.models = append(out.models, item)
	}
	agents, err := get("/api/agent")
	if err != nil {
		return out, true, err
	}
	out.modes = nil
	for _, a := range agents {
		if a["hidden"] != true && a["mode"] != "subagent" && str(a["id"]) != "" {
			mode := result{"id": a["id"], "label": a["name"]}
			if desc := str(a["description"]); desc != "" {
				mode["description"] = desc
			}
			out.modes = append(out.modes, mode)
		}
	}
	if len(out.models) == 0 {
		out.failure = "OpenCode reported no enabled models for this profile."
	}
	return out, true, nil
}
