package daemon

import (
	"maps"
	"net"
	"net/url"
	"reflect"
	"slices"
	"strings"
)

func speechURL(raw string) *url.URL {
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.ForceQuery {
		return nil
	}
	if u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()) {
		return u
	}
	return nil
}

func speechKeys(kind, provider string) []string {
	keys := []string{"provider"}
	if kind != "turnDetection" {
		keys = append(keys, "model")
	}
	if kind == "stt" {
		keys = append(keys, "language")
	}
	if kind == "stt" || kind == "tts" {
		if provider == "openai" {
			keys = append(keys, "apiKey", "baseUrl")
			if kind == "stt" {
				keys = append(keys, "confidenceThreshold")
			} else {
				keys = append(keys, "voice")
			}
		} else if kind == "tts" {
			keys = append(keys, "speakerId", "speed")
		}
	}
	return keys
}

func (a *access) speechSite(feature, kind string) result {
	v, _ := a.relay.live.Value("features." + feature + "." + kind)
	raw := object(v)
	s := result{}
	for _, k := range speechKeys(kind, str(raw["provider"])) {
		if val, ok := raw[k]; ok {
			switch val.(type) {
			case string, float64:
				s[k] = val
			}
		}
	}
	if (kind == "stt" || kind == "tts") && s["provider"] == nil {
		s["provider"] = "local"
	}
	return s
}

func (a *access) readSpeech() result {
	features := result{}
	for _, feature := range []string{"dictation", "voiceMode"} {
		enabled, ok := a.relay.live.Value("features." + feature + ".enabled")
		if !ok {
			enabled = feature == "dictation"
		}
		v := result{"enabled": enabled}
		for _, kind := range []string{"stt", "tts", "llm", "turnDetection"} {
			if feature == "dictation" && kind != "stt" {
				continue
			}
			s := a.speechSite(feature, kind)
			if len(s) == 0 {
				continue
			}
			if s["provider"] == "openai" && (kind == "stt" || kind == "tts") {
				s["hasApiKey"] = str(s["apiKey"]) != ""
				delete(s, "apiKey")
				u := speechURL(str(s["baseUrl"]))
				s["hasCustomBaseUrl"] = u != nil && !strings.EqualFold(u.Hostname(), "api.openai.com")
				if u == nil {
					delete(s, "baseUrl")
				}
			}
			v[kind] = s
		}
		features[feature] = v
	}
	return features
}

func (a *access) speechFields(fields, patch result) error {
	if patch == nil {
		return invalid
	}
	for feature, v := range patch {
		if (feature != "dictation" && feature != "voiceMode") || object(v) == nil {
			return invalid
		}
		for kind, value := range object(v) {
			path := "features." + feature + "." + kind
			if kind == "enabled" {
				if _, ok := value.(bool); value != nil && !ok {
					return invalid
				}
				fields[path] = value
				continue
			}
			changes := object(value)
			if changes == nil || kind != "stt" && (feature != "voiceMode" || !slices.Contains([]string{"tts", "llm", "turnDetection"}, kind)) {
				return invalid
			}
			old := a.speechSite(feature, kind)
			next := maps.Clone(old)
			audio := kind == "stt" || kind == "tts"
			if provider, ok := changes["provider"]; audio && ok && provider != old["provider"] {
				next = result{}
			}
			for k, val := range changes {
				switch x := val.(type) {
				case nil:
					delete(next, k)
				case string:
					if k == "speed" || k == "speakerId" || k == "confidenceThreshold" || len(x) > 4096 || strings.ContainsAny(x, "\r\n\x00") {
						return invalid
					}
					if x = strings.TrimSpace(x); x == "" {
						delete(next, k)
					} else {
						next[k] = x
					}
				case float64:
					if k == "speakerId" && x >= 0 && x == float64(int(x)) || k == "speed" && x > 0 || k == "confidenceThreshold" {
						next[k] = x
					} else {
						return invalid
					}
				default:
					return invalid
				}
			}
			if audio {
				if next["provider"] == nil {
					next["provider"] = "local"
				}
				if next["provider"] != "local" && next["provider"] != "openai" {
					return invalid
				}
				if next["provider"] == "local" && localModel(next, kind) == nil {
					return invalid
				}
				if base := str(next["baseUrl"]); base != "" && speechURL(base) == nil {
					return invalid
				}
				if _, explicit := changes["apiKey"]; !explicit && old["baseUrl"] != next["baseUrl"] {
					delete(next, "apiKey")
				}
			}
			for k := range next {
				if !slices.Contains(speechKeys(kind, str(next["provider"])), k) {
					return invalid
				}
			}
			fields[path] = next
		}
	}
	return nil
}

func (a *access) speechCapabilities() result {
	modes := result{}
	for k, feature := range map[string]string{"dictation": "dictation", "voice": "voiceMode"} {
		enabled := object(object(a.clientSettings["features"])[feature])["enabled"] == true
		reason := ""
		if !enabled {
			reason = "Turn on " + k + " in Settings > Voice."
		} else if feature == "voiceMode" && a.speechSite(feature, "tts")["provider"] == "local" && !ttsReady() {
			reason = localTTSUnavailable
		} else {
			for _, kind := range []string{"stt", "tts"} {
				if kind == "tts" && feature == "dictation" {
					continue
				}
				s := a.audioSite(feature, kind)
				if m := localModel(s, kind); m != nil && !m.installed(a.modelPath(m)) {
					reason = "Missing local speech model: " + m.Label
					break
				}
				if !speechAvailable(s, kind) {
					reason = "Speech service unavailable: " + kind
					break
				}
			}
		}
		modes[k] = result{"enabled": enabled, "reason": reason}
	}
	return result{"voice": modes}
}

// Any site change, including a rotated API key that looks identical after
// redaction, invalidates outstanding audio before the new endpoint is used.
func (a *access) refreshSpeech() {
	var next []any
	for _, key := range []string{"features.dictation", "features.voiceMode", "providers.local.sttSha256"} {
		v, _ := a.relay.live.Value(key)
		next = append(next, v)
	}
	if reflect.DeepEqual(a.speechConfig, next) {
		return
	}
	a.speechConfig = next
	for p := range a.peers {
		if p.dict != nil {
			p.dictError(p.dict.id, "Speech settings changed", true)
		}
		p.stopSpeech()
	}
}
