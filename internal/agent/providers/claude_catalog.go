package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/proc"
)

const (
	claudeCatalogWait        = 5 * time.Second
	claudeCatalogExitGrace   = 60 * time.Second
	claudeCatalogDirPrefix   = "byspace-claude-discovery-"
	claudeCatalogOutputLimit = 1024 * 1024
)

type claudeCatalogProcess struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	dir   string
	done  chan struct{}
}

var claudeCatalogProcesses = struct {
	sync.Mutex
	active map[*claudeCatalogProcess]struct{}
}{active: make(map[*claudeCatalogProcess]struct{})}

// ProbeClaudeModels asks Claude Code for the model catalog it announced during startup. It sends
// no user message and runs with no tools, MCP servers, hooks, or persisted session.
func ProbeClaudeModels(ctx context.Context, providerConfig map[string]any) (map[string]struct{}, error) {
	command := "claude"
	args := []string(nil)
	configured, err := configCommandArgv(providerConfig)
	if err != nil {
		return nil, fmt.Errorf("providers.claude.%w", err)
	}
	if len(configured) > 0 {
		command = configured[0]
		args = append(args, configured[1:]...)
	}
	probeCtx, cancel := context.WithTimeout(ctx, claudeCatalogWait)
	defer cancel()
	binary := command
	if !filepath.IsAbs(command) {
		binary = execres.Find(probeCtx, command)
	}
	if binary == "" {
		return nil, fmt.Errorf("Claude model discovery: executable %q was not found", command)
	}
	dir, err := os.MkdirTemp("", claudeCatalogDirPrefix)
	if err != nil {
		return nil, fmt.Errorf("Claude model discovery: create temporary directory: %w", err)
	}
	// This is the same read-only, user-settings-only query as the Agent SDK. Closing stdin without
	// writing a user frame lets initialization finish without creating a native session.
	args = append(args,
		"-p", "--output-format", "stream-json", "--input-format", "stream-json", "--verbose",
		"--permission-prompt-tool", "stdio", "--tools", "", "--mcp-config", `{"mcpServers":{}}`,
		"--settings", `{"disableAllHooks":true}`, "--setting-sources", "user", "--no-session-persistence",
	)
	if err := probeCtx.Err(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	cmd := proc.Command(binary, args...)
	cmd.Dir = dir
	cmd.Env = claudeDiscoveryEnv(providerConfig)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("Claude model discovery: stdout: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("Claude model discovery: stdin: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("Claude model discovery: start: %w", err)
	}
	process := &claudeCatalogProcess{cmd: cmd, stdin: stdin, dir: dir, done: make(chan struct{})}
	claudeCatalogProcesses.Lock()
	claudeCatalogProcesses.active[process] = struct{}{}
	claudeCatalogProcesses.Unlock()
	result := make(chan struct {
		models map[string]struct{}
		err    error
	}, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 64*1024), claudeCatalogOutputLimit)
		for scanner.Scan() {
			models, err := mapClaudeDiscoveredModels(scanner.Bytes())
			if err == nil {
				result <- struct {
					models map[string]struct{}
					err    error
				}{models: models}
				return
			}
		}
		if err := scanner.Err(); err != nil {
			result <- struct {
				models map[string]struct{}
				err    error
			}{err: fmt.Errorf("Claude model discovery: read startup catalog: %w", err)}
			return
		}
		result <- struct {
			models map[string]struct{}
			err    error
		}{err: errors.New("Claude model discovery: CLI exited without a startup model catalog")}
	}()
	go func() {
		_ = cmd.Wait()
		close(process.done)
		_ = os.RemoveAll(dir)
		claudeCatalogProcesses.Lock()
		delete(claudeCatalogProcesses.active, process)
		claudeCatalogProcesses.Unlock()
	}()
	waitCtx, cancel := context.WithTimeout(probeCtx, claudeCatalogWait)
	defer cancel()
	select {
	case got := <-result:
		_ = stdin.Close()
		// Let Claude finish any OAuth refresh it began before closing its input. Killing it here
		// can persist a rotated refresh token without its matching access token.
		go retireClaudeCatalogProcess(process)
		return got.models, got.err
	case <-process.done:
		_ = stdin.Close()
		select {
		case got := <-result:
			return got.models, got.err
		case <-time.After(10 * time.Millisecond):
			return nil, errors.New("Claude model discovery: CLI exited without a startup model catalog")
		}
	case <-waitCtx.Done():
		_ = stdin.Close()
		go retireClaudeCatalogProcess(process)
		if errors.Is(waitCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return nil, errors.New("Claude model discovery timed out")
		}
		return nil, waitCtx.Err()
	}
}

func retireClaudeCatalogProcess(process *claudeCatalogProcess) {
	timer := time.NewTimer(claudeCatalogExitGrace)
	defer timer.Stop()
	select {
	case <-process.done:
	case <-timer.C:
		_ = process.cmd.Process.Kill()
		<-process.done
	}
}

// ShutdownClaudeModelDiscoveries bounds process and temporary-directory lifetime on daemon close.
func ShutdownClaudeModelDiscoveries() {
	claudeCatalogProcesses.Lock()
	active := make([]*claudeCatalogProcess, 0, len(claudeCatalogProcesses.active))
	for process := range claudeCatalogProcesses.active {
		active = append(active, process)
	}
	claudeCatalogProcesses.Unlock()
	for _, process := range active {
		_ = process.stdin.Close()
		_ = process.cmd.Process.Kill()
	}
	for _, process := range active {
		<-process.done
	}
}

func claudeDiscoveryEnv(config map[string]any) []string {
	env := home.ExternalProcessEnv(os.Environ())
	configured, _ := config["env"].(map[string]any)
	for key, value := range configured {
		text, ok := value.(string)
		if !ok {
			continue
		}
		prefix := strings.ToUpper(key) + "="
		filtered := env[:0]
		for _, entry := range env {
			if !strings.HasPrefix(strings.ToUpper(entry), prefix) {
				filtered = append(filtered, entry)
			}
		}
		env = append(filtered, key+"="+text)
	}
	return execres.AppendStandardDirs(env)
}

func mapClaudeDiscoveredModels(raw []byte) (map[string]struct{}, error) {
	var frame struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
		Models  []struct {
			Value string `json:"value"`
			ID    string `json:"id"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &frame); err != nil {
		return nil, fmt.Errorf("Claude model discovery: invalid startup catalog: %w", err)
	}
	if frame.Type != "system" || frame.Subtype != "init" {
		return nil, errors.New("Claude model discovery: expected system init catalog")
	}
	models := make(map[string]struct{}, len(frame.Models))
	for _, model := range frame.Models {
		id := strings.TrimSpace(model.Value)
		if id == "" {
			id = strings.TrimSpace(model.ID)
		}
		if id != "" {
			models[id] = struct{}{}
		}
	}
	if len(models) == 0 {
		return nil, errors.New("Claude model discovery: CLI returned no models")
	}
	return models, nil
}
