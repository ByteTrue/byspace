// Package mcphub is the MCP Hub: an MCP server over stdio that gives local agents BySpace's
// capabilities (Vision, Image and Web search) without a daemon route.
//
// Adapted from Satchel's internal/mcpserver/server.go, which follows Magpie's MCP tools
// (internal/mcp/ in github.com/magpie-sh/magpie). Tool names, input schemas, defaults and
// result text stay Magpie-compatible; descriptions and instructions add discovery wording.
package mcphub

import (
	"context"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ByteTrue/byspace/internal/mcphub/config"
)

// ServerName is the Hub's name in the connect entry and in its MCP server info.
const ServerName = "byspace-mcp-hub"

// Title is the Hub's display name in its MCP server info.
const Title = "BySpace MCP Hub"

// Server serves the Hub's tools for one BySpace home.
type Server struct {
	home         string
	version      string
	capabilities config.Capabilities
	description  string

	// generationWait is how long a generation tool call waits before answering with a task id;
	// generationProgress is how often a waiting call reports progress; videoWait bounds one wait
	// on a vendor's video task.
	generationWait     time.Duration
	generationProgress time.Duration
	videoWait          time.Duration
}

// New reads the capability switches from the home's Hub config. They stay fixed for the
// server's life: the agent sees a changed switch in its next session. Vendor settings are read
// again on every tool call.
func New(home, version string) (*Server, error) {
	cfg, err := config.Load(home)
	if err != nil {
		return nil, err
	}
	return &Server{
		home: home, version: version, capabilities: cfg.Capabilities, description: Description(cfg),
		generationWait: defaultGenerationWait, generationProgress: defaultGenerationProgress,
		videoWait: defaultVideoWait,
	}, nil
}

// Serve runs the MCP session over transport until the client disconnects or ctx ends.
func (s *Server) Serve(ctx context.Context, transport mcp.Transport) error {
	instructions := []string{s.description}
	if s.capabilities.Vision {
		instructions = append(instructions, visionInstructions)
	}
	if s.capabilities.WebSearch {
		instructions = append(instructions, webSearchInstructions)
	}
	if s.capabilities.Image {
		instructions = append(instructions, imageInstructions)
	}
	server := mcp.NewServer(
		&mcp.Implementation{Name: ServerName, Title: Title, Description: s.description, Version: s.version},
		&mcp.ServerOptions{HasTools: true, Instructions: strings.Join(instructions, "\n")},
	)
	if s.capabilities.Vision {
		s.addVisionTools(server)
	}
	if s.capabilities.WebSearch {
		s.addWebTools(server)
	}
	if s.capabilities.Image {
		jobs := newGenerationManager(ctx, s.generationWait)
		jobs.progressEvery = s.generationProgress
		defer jobs.Close()
		s.addImageTools(server, jobs)
	}
	return server.Run(ctx, transport)
}

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

func boolPointer(value bool) *bool { return &value }
