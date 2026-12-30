package terminal

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ByteTrue/byspace/internal/home"
)

// PersistedTerminalSession identifies a tab for loss reporting. It never authorizes a launch.
type PersistedTerminalSession struct {
	ID          string `json:"id"`
	Cwd         string `json:"cwd"`
	WorkspaceID string `json:"workspaceId"`
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
}

// TerminalSessionsFile is where the tab list lives under $BYSPACE_HOME.
func TerminalSessionsFile(homeDir string) string {
	return filepath.Join(homeDir, "terminal-sessions.json")
}

// LoadPersistedTerminals reads the tab list, returning nil when there is none.
//
// A malformed file reads as "no tabs": a broken side file must not stop the daemon from starting.
func LoadPersistedTerminals(homeDir string) []PersistedTerminalSession {
	raw, err := os.ReadFile(TerminalSessionsFile(homeDir))
	if err != nil {
		return nil
	}
	var sessions []PersistedTerminalSession
	if json.Unmarshal(raw, &sessions) != nil {
		return nil
	}
	// Loss notices need both an identity and a scope.
	out := make([]PersistedTerminalSession, 0, len(sessions))
	for _, session := range sessions {
		if session.ID == "" || session.Cwd == "" {
			continue
		}
		out = append(out, session)
	}
	return out
}

// SavePersistedTerminals writes the tab list atomically.
//
// Record live tabs after membership changes and before committing a handoff.
func SavePersistedTerminals(homeDir string, sessions []PersistedTerminalSession) error {
	if sessions == nil {
		sessions = []PersistedTerminalSession{}
	}
	raw, err := json.MarshalIndent(sessions, "", "  ")
	if err != nil {
		return err
	}
	return home.WriteAtomic(TerminalSessionsFile(homeDir), append(raw, '\n'), 0o600)
}
