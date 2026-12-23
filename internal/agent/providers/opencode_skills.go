package providers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func (s *OpenCodeSession) listSkillsFromServer(ctx context.Context) []sdk.SlashCommand {
	s.mu.Lock()
	baseURL := s.baseURL
	cwd := s.cwd
	version := s.version
	path := "/skill"
	if version == 2 {
		path = "/api/skill"
	}
	s.mu.Unlock()
	if baseURL == "" {
		return nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return nil
	}
	if query := openCodeLocationQuery(version, cwd); query != "" {
		request.URL.RawQuery = strings.TrimPrefix(query, "?")
	}
	resp, err := s.httpClient.Do(request)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}
	type skillEntry struct {
		Name        string
		Description string
		Location    string
	}
	var entries []skillEntry
	if err := json.Unmarshal(payload, &entries); err != nil {
		var envelope struct {
			Data []skillEntry
		}
		if err := json.Unmarshal(payload, &envelope); err != nil {
			return nil
		}
		entries = envelope.Data
	}
	skills := make([]sdk.SlashCommand, 0, len(entries))
	for _, entry := range entries {
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			continue
		}
		description := strings.TrimSpace(entry.Description)
		if description == "" {
			description = "skill"
		}
		scope := "user"
		if cwd != "" && entry.Location != "" {
			rel, err := filepath.Rel(filepath.Clean(cwd), filepath.Clean(entry.Location))
			if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel) {
				scope = "project"
			}
		}
		skills = append(skills, sdk.SlashCommand{
			Name: name, Description: description, Kind: "skill", Source: "skill", Scope: scope, Path: entry.Location,
		})
	}
	return skills
}
