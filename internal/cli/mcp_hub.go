package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/mcphub"
	"github.com/ByteTrue/byspace/internal/mcphub/config"
)

const mcpHubUsageText = `byspace mcp-hub <serve|config>

  serve   run the MCP Hub over stdio; an agent's MCP configuration starts it
  config  print the connect entry to add to an agent's MCP configuration
`

func runMCPHubCmd(version string, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("missing mcp-hub subcommand\n\n%s", mcpHubUsageText)
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, mcpHubUsageText)
		return nil
	case "serve":
		return runMCPHubServe(version)
	case "config":
		return runMCPHubConfig(stdout)
	default:
		return fmt.Errorf("unknown mcp-hub subcommand %q\n\n%s", args[0], mcpHubUsageText)
	}
}

// runMCPHubServe speaks MCP on stdin and stdout; stdout carries nothing else.
func runMCPHubServe(version string) error {
	homeDir, err := home.Resolve("")
	if err != nil {
		return err
	}
	server, err := mcphub.New(homeDir, version)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := server.Serve(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func runMCPHubConfig(stdout io.Writer) error {
	homeDir, err := home.Resolve("")
	if err != nil {
		return err
	}
	cfg, err := config.Load(homeDir)
	if err != nil {
		return err
	}
	entry, err := mcphub.Connect(homeDir, cfg.Capabilities)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s\n", data)
	return err
}
