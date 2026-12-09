package mcphub

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ByteTrue/byspace/internal/mcphub/config"
	"github.com/ByteTrue/byspace/internal/mcphub/vision"
)

// Adapted from Satchel's internal/mcpserver/server.go (analyze_image) and internal/cli/vision.go.

const visionInstructions = "analyze_image looks at an image with the vision model chosen in BySpace's MCP Hub settings and answers in text: for a model or agent that can't see images, or to read a screenshot, chart or diagram."

var analyzeImageSchema = json.RawMessage(`{"type":"object","properties":{"image":{"type":"string","description":"The image: a path to an image file on this computer (PNG, JPEG, GIF or WebP), absolute or relative to the MCP process's working directory, an http(s) URL, or a data URL (data:image/png;base64,...)."},"prompt":{"type":"string","description":"What to find out about the image. Without it the image is described in full: its text transcribed, its layout, charts and diagrams."}},"required":["image"]}`)

type analyzeImageInput struct {
	Image  string `json:"image"`
	Prompt string `json:"prompt,omitempty"`
}

type analyzeImageOutput struct {
	Text string `json:"text"`
}

func (s *Server) addVisionTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "analyze_image",
		Title:       "Analyze image",
		Description: "Looks at an image and answers in text: what the prompt asks of it, or, with no prompt, a full description with all its text transcribed. Use it to read screenshots, error dialogs, charts, diagrams and photos when you can't see images yourself.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPointer(false)},
		InputSchema: analyzeImageSchema,
	}, s.analyzeImage)
}

// analyzeImage reads the vision settings on every call, so a changed vendor, model or key applies
// to the next call without restarting the session.
func (s *Server) analyzeImage(ctx context.Context, _ *mcp.CallToolRequest, input analyzeImageInput) (*mcp.CallToolResult, analyzeImageOutput, error) {
	input.Image = strings.TrimSpace(input.Image)
	if input.Image == "" {
		return nil, analyzeImageOutput{}, errors.New("analyze_image needs an image: a file path, an http(s) URL or a data URL")
	}
	cfg, err := config.Load(s.home)
	if err != nil {
		return nil, analyzeImageOutput{}, err
	}
	settings, err := config.ResolveVision(cfg)
	if err != nil {
		return nil, analyzeImageOutput{}, err
	}
	answer, err := vision.Analyze(ctx, vision.Vendor{
		API: string(settings.API), BaseURL: settings.BaseURL, APIKey: settings.APIKey, Model: settings.Model, Headers: settings.Headers,
	}, input.Image, input.Prompt)
	if err != nil {
		return nil, analyzeImageOutput{}, err
	}
	if strings.TrimSpace(answer.Text) == "" {
		return nil, analyzeImageOutput{}, errors.New("vision model returned no text")
	}
	return textResult(answer.Text), analyzeImageOutput{Text: answer.Text}, nil
}
