package daemon

import (
	"errors"
	"strconv"
	"strings"
)

// The same private database as device authorization. Profile generations keep
// a reused display ID from inheriting a retired instance's account.
const profileSecretSchema = `
CREATE TABLE IF NOT EXISTS provider_instance_secrets (
 instance TEXT NOT NULL, generation TEXT NOT NULL, field TEXT NOT NULL,
 value BLOB NOT NULL, PRIMARY KEY(instance,generation,field)
);`

func credentialSource(cfg result) string {
	return str(object(cfg["instanceSettings"])["credentialSource"])
}

const missingProfileCredential = "Set the selected provider credential on the host desktop"

func explicitCredential(cfg result) bool {
	source := credentialSource(cfg)
	return source != "" && source != "cli_login"
}

func credentialFields(base string) []result {
	options := []result{{"value": "cli_login", "label": "CLI login"}, {"value": "api_key", "label": "API key"}}
	if base == "claude" {
		options = append(options, result{"value": "oauth_token", "label": "OAuth token"})
	}
	fields := []result{{"type": "select", "key": "credentialSource", "label": "Credential source", "default": "cli_login", "options": options}}
	for _, option := range options[1:] {
		key := "apiKey"
		if option["value"] == "oauth_token" {
			key = "oauthToken"
		}
		fields = append(fields, result{"type": "secret", "key": key, "label": option["label"], "required": true, "visibleWhen": result{"key": "credentialSource", "equals": option["value"]}})
	}
	return fields
}

func secretFields(base string) result {
	status := result{"apiKey": false}
	if base == "claude" {
		status["oauthToken"] = false
	}
	return status
}

func (a *access) profileSecretStatus(id, base string, cfg result) result {
	status := secretFields(base)
	if a.db == nil {
		return status
	}
	rows, err := a.db.Query("SELECT field FROM provider_instance_secrets WHERE instance=? AND generation=?", id, profileGeneration(cfg))
	if err != nil {
		return status
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if rows.Scan(&key) == nil && status[key] != nil {
			status[key] = true
		}
	}
	return status
}

func (a *access) saveProfileSecrets(p *peer, id string, updates result) (result, error) {
	if p == nil || !p.private || p.account != "owner" {
		return nil, denied
	}
	cfg := object(a.sessions.instances[id])
	base := id
	if !registeredProvider(id) {
		base = str(cfg["extends"])
	}
	if a.db == nil || !instanceName.MatchString(id) || (base != "codex" && base != "claude") || len(updates) == 0 {
		return nil, invalid
	}
	allowed := secretFields(base)
	for k, v := range updates {
		if allowed[k] == nil || v != nil && (strings.TrimSpace(str(v)) == "" || len(str(v)) > 16384 || strings.ContainsAny(str(v), "\r\n\x00")) {
			return nil, invalid
		}
	}
	tx, err := a.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for k, v := range updates {
		if v == nil {
			_, err = tx.Exec("DELETE FROM provider_instance_secrets WHERE instance=? AND generation=? AND field=?", id, profileGeneration(cfg), k)
		} else {
			var protected []byte
			protected, err = protectProviderValue([]byte(str(v)))
			if err == nil {
				_, err = tx.Exec("INSERT OR REPLACE INTO provider_instance_secrets(instance,generation,field,value) VALUES(?,?,?,?)", id, profileGeneration(cfg), k, protected)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	a.invalidateProviders(func(provider string) bool { return provider == id })
	return a.profileSecretStatus(id, base, cfg), nil
}

// Resolve only the selected field immediately before starting the built-in
// CLI. Refuse custom commands and never fall back to an unrelated login.
func (a *access) profileAuth(id, base string, cfg result) ([]string, error) {
	if !explicitCredential(cfg) {
		return nil, nil
	}
	missing := errors.New(missingProfileCredential)
	if a.db == nil || hasProviderOverride(cfg) {
		return nil, missing
	}
	key, env := "apiKey", "OPENAI_API_KEY"
	switch {
	case base == "claude" && credentialSource(cfg) == "oauth_token":
		key, env = "oauthToken", "CLAUDE_CODE_OAUTH_TOKEN"
	case base == "claude" && credentialSource(cfg) == "api_key":
		env = "ANTHROPIC_API_KEY"
	case base == "codex" && credentialSource(cfg) == "api_key":
	default:
		return nil, missing
	}
	var data []byte
	if err := a.db.QueryRow("SELECT value FROM provider_instance_secrets WHERE instance=? AND generation=? AND field=?", id, profileGeneration(cfg), key).Scan(&data); err != nil {
		return nil, missing
	}
	value, err := unprotectProviderValue(data)
	if err != nil || len(value) == 0 {
		return nil, missing
	}
	return []string{env + "=" + string(value)}, nil
}

func codexKeyArgs(id, endpoint string) []string {
	endpoint = strings.TrimRight(endpoint, "/")
	if endpoint == "" {
		endpoint = "https://api.openai.com"
	}
	if !strings.HasSuffix(endpoint, "/v1") {
		endpoint += "/v1"
	}
	key := "paseo:" + id
	args := []string{"-c", "model_provider=" + strconv.Quote(key)}
	for _, entry := range []string{`name="OpenAI API key"`, "base_url=" + strconv.Quote(endpoint), `wire_api="responses"`, `env_key="OPENAI_API_KEY"`, "requires_openai_auth=false"} {
		args = append(args, "-c", "model_providers."+key+"."+entry)
	}
	return args
}
