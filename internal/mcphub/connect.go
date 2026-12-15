package mcphub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ByteTrue/byspace/internal/mcphub/config"
)

// ConnectEntry is the MCP configuration an agent's harness registers to start the Hub.
type ConnectEntry struct {
	MCPServers map[string]ServerEntry `json:"mcpServers"`
}

// ServerEntry starts `byspace mcp-hub serve` for one BySpace home.
type ServerEntry struct {
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	Description string            `json:"description"`
	Env         map[string]string `json:"env,omitempty"`
}

// Connect builds the connect entry for the BySpace home and its Hub config.
//
// The command is ~/.local/bin/byspace when that link leads to the running binary, so the entry
// survives app updates; otherwise it is the running binary's resolved path. BYSPACE_HOME is set
// only for a home other than the default ~/.byspace.
func Connect(home string, cfg *config.Config) (ConnectEntry, error) {
	executable, err := os.Executable()
	if err != nil {
		return ConnectEntry{}, err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return ConnectEntry{}, err
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return ConnectEntry{}, err
	}
	binDir := strings.TrimSpace(os.Getenv("BYSPACE_BIN_DIR"))
	if binDir == "" {
		binDir = filepath.Join(userHome, ".local", "bin")
	}
	command := executable
	cliPath := filepath.Join(binDir, cliFileName())
	// Compare file identities: Windows may open a CLI through a directory junction
	// even when EvalSymlinks cannot resolve that path to a canonical string.
	if cli, err := os.Stat(cliPath); err == nil {
		if running, err := os.Stat(executable); err == nil && os.SameFile(cli, running) {
			command = cliPath
		}
	}
	entry := ServerEntry{
		Command:     command,
		Args:        []string{"mcp-hub", "serve"},
		Description: Description(cfg),
	}
	if filepath.Clean(home) != filepath.Join(userHome, ".byspace") {
		entry.Env = map[string]string{"BYSPACE_HOME": home}
	}
	return ConnectEntry{MCPServers: map[string]ServerEntry{ServerName: entry}}, nil
}

// cliFileName is the name the installers give the binary in the bin directory.
func cliFileName() string {
	if runtime.GOOS == "windows" {
		return "byspace.exe"
	}
	return "byspace"
}

// ConnectJSON is the connect entry as the indented JSON that `byspace mcp-hub config` prints and
// the settings page shows.
func ConnectJSON(home string, cfg *config.Config) (string, error) {
	entry, err := Connect(home, cfg)
	if err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}
