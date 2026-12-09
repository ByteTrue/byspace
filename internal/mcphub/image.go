package mcphub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ByteTrue/byspace/internal/mcphub/config"
	"github.com/ByteTrue/byspace/internal/mcphub/imagegen"
	"github.com/ByteTrue/byspace/internal/mcphub/localfile"
)

// Adapted from Satchel's internal/mcpserver/server.go (generation tools) and internal/cli/mcp.go
// (the image adapter).

const imageInstructions = "generate_image draws or edits images and generate_video makes short videos with the vendors and models chosen in BySpace's MCP Hub settings, saving them without overwriting. When one is not ready within about 20 seconds it answers with an id: wait for it with generation_result instead of asking again."

const (
	defaultGenerationWait     = 20 * time.Second
	defaultGenerationProgress = 5 * time.Second
)

var (
	generateImageSchema    = json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string","description":"What to draw, or how to change the reference images."},"size":{"type":"string","description":"WIDTHxHEIGHT (1024x1024, 1536x1024, 1024x1536) or an aspect ratio (16:9). Default: the model's."},"n":{"type":["integer","number","string"],"description":"How many images (default 1)."},"reference_images":{"type":"array","items":{"type":"string"},"description":"Images to edit or draw from: local paths or public HTTP(S) URLs."},"quality":{"type":"string","enum":["low","medium","high","xhigh","max","auto"],"description":"low, medium, high, xhigh, max or auto, for models that take it (xhigh and max: GPT Image 2.5 and later)."},"complexity":{"type":"string","enum":["low","medium","high"],"description":"low, medium or high: how much detail GPT Image 2.6 and later put in (default high)."},"background":{"type":"string","description":"transparent, opaque or auto, for models that take it."},"resolution":{"type":"string","enum":["1K","2K","4K","auto"],"description":"How large to draw: 1K, 2K or 4K on the long side, with size's aspect ratio, for models that take it; auto for the model's own. Default: the user's setting."},"path":{"type":"string","description":"Where to save: a file or folder, relative to the MCP process's working directory or absolute; never overwritten."}},"required":["prompt"]}`)
	generationResultSchema = json.RawMessage(`{"type":"object","properties":{"id":{"type":"string","description":"The id generate_image or generate_video answered with."}},"required":["id"]}`)
)

// ImageCount decodes generate_image's n as Magpie does: a JSON number or a numeric string,
// held to 1..4. Anything else leaves it unset, which means 1.
type ImageCount int

func (count *ImageCount) UnmarshalJSON(data []byte) error {
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	number, ok := numericArgument(value)
	if !ok {
		return nil
	}
	*count = ImageCount(int(min(max(number, 1), 4)))
	return nil
}

// GenerateInput is generate_image's arguments. None of them selects a vendor, model or
// credential: those come from the Hub config alone.
type GenerateInput struct {
	Prompt          string     `json:"prompt"`
	Size            string     `json:"size,omitempty"`
	N               ImageCount `json:"n,omitempty"`
	ReferenceImages []string   `json:"reference_images,omitempty"`
	Quality         string     `json:"quality,omitempty"`
	Complexity      string     `json:"complexity,omitempty"`
	Background      string     `json:"background,omitempty"`
	Resolution      string     `json:"resolution,omitempty"`
	Path            string     `json:"path,omitempty"`
}

// GenerationResult is a finished generation, as its result text reports it.
type GenerationResult struct {
	Kind          string
	Text          string
	Files         []string
	Model         string
	Pixels        []string
	Tier          string
	RevisedPrompt string
	NotSaved      []string
	Seconds       int
}

type generationResultInput struct {
	ID string `json:"id"`
}

type generationToolOutput struct {
	Status string   `json:"status"`
	ID     string   `json:"id,omitempty"`
	Text   string   `json:"text,omitempty"`
	Files  []string `json:"files,omitempty"`
}

func (s *Server) addImageTools(server *mcp.Server, jobs *generationManager) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "generate_image",
		Title: "Generate image",
		Description: "Generate an image from a text prompt, or edit/combine images given as reference_images, with the image model configured in BySpace's MCP Hub settings. " +
			"Saves the images to the configured output folder without overwriting. When it is not ready within about 20 seconds, the answer is an id to wait on with generation_result instead. " +
			"Write a detailed prompt: subject, style, composition, colours, any text to render exactly.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: boolPointer(false), OpenWorldHint: boolPointer(true)},
		InputSchema: generateImageSchema,
	}, func(ctx context.Context, req *mcp.CallToolRequest, input GenerateInput) (*mcp.CallToolResult, generationToolOutput, error) {
		return s.startImage(ctx, req, jobs, input)
	})
	s.addVideoTool(server, jobs)
	mcp.AddTool(server, &mcp.Tool{
		Name:  "generation_result",
		Title: "Generation result",
		Description: "Wait for an image or video that generate_image or generate_video said is still being made, by the id it gave, and get it. " +
			"It answers within about 20 seconds: if it is still not ready, call this again with the same id (don't generate it again).",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPointer(false)},
		InputSchema: generationResultSchema,
	}, func(ctx context.Context, req *mcp.CallToolRequest, input generationResultInput) (*mcp.CallToolResult, generationToolOutput, error) {
		return waitGeneration(ctx, req, jobs, input)
	})
}

// startImage reads the Image settings for this call and checks the arguments before anything
// runs, so a setup or argument error answers at once instead of from the task.
func (s *Server) startImage(ctx context.Context, req *mcp.CallToolRequest, jobs *generationManager, input GenerateInput) (*mcp.CallToolResult, generationToolOutput, error) {
	input.Prompt = strings.TrimSpace(input.Prompt)
	if input.Prompt == "" {
		return nil, generationToolOutput{}, errors.New("generate_image needs a prompt")
	}
	input.N = min(max(input.N, 1), 4)
	cfg, err := config.Load(s.home)
	if err != nil {
		return nil, generationToolOutput{}, err
	}
	route, err := config.ResolveImage(cfg)
	if err != nil {
		return nil, generationToolOutput{}, err
	}
	tier, err := imagegen.ImageTier(input.Resolution, input.Size, route.Resolution)
	if err != nil {
		return nil, generationToolOutput{}, err
	}
	references, err := resolveMediaPaths(input.ReferenceImages)
	if err != nil {
		return nil, generationToolOutput{}, err
	}
	return startMediaGeneration(ctx, jobs, "image", route.OutputDir, func(ctx context.Context) (GenerationResult, error) {
		return generateImage(ctx, route, tier, references, input)
	}, progressNotifier(req))
}

func generateImage(ctx context.Context, route config.ResolvedImage, tier string, references []string, input GenerateInput) (GenerationResult, error) {
	images, err := imagegen.Generate(ctx, imagegen.Vendor{
		API: route.API, BaseURL: route.BaseURL, APIKey: route.APIKey,
		Model: route.Model, Headers: route.Headers,
	}, imagegen.Request{
		Prompt: input.Prompt, Images: references, N: int(input.N), Size: input.Size,
		Quality: input.Quality, Complexity: input.Complexity, Background: input.Background,
		Resolution: tier,
	})
	if err != nil {
		return GenerationResult{}, err
	}
	outputImages := make([]OutputImage, 0, len(images))
	var pixels []string
	revised, modelText := "", ""
	for _, image := range images {
		outputImages = append(outputImages, OutputImage{Data: image.Data, MIMEType: image.MIMEType})
		if px := PixelsOf(image.Data); px != "" {
			pixels = append(pixels, px)
		}
		if revised == "" {
			revised = strings.TrimSpace(image.RevisedPrompt)
		}
		if modelText == "" {
			modelText = strings.TrimSpace(image.Text)
		}
	}
	paths, saveErr := SaveGenerationImages(route.OutputDir, input.Path, input.Prompt, outputImages)
	var notSaved []string
	if saveErr != nil && len(paths) > 0 {
		notSaved = append(notSaved, saveErr.Error())
		saveErr = nil
	}
	if saveErr != nil {
		return GenerationResult{}, saveErr
	}
	if len(paths) == 0 {
		return GenerationResult{}, errors.New("vendor returned no usable generated images")
	}
	return GenerationResult{
		Kind: "image", Files: paths, Model: route.Model, Pixels: pixels,
		Tier: tier, RevisedPrompt: revised, NotSaved: notSaved, Text: modelText,
	}, nil
}

// resolveMediaPaths resolves local reference images against the working directory; URLs pass
// through for the vendor to fetch.
func resolveMediaPaths(references []string) ([]string, error) {
	out := make([]string, len(references))
	for i, reference := range references {
		reference = strings.TrimSpace(reference)
		if reference == "" || hasRemoteMediaScheme(reference) {
			out[i] = reference
			continue
		}
		resolved, err := localfile.Resolve(reference)
		if err != nil {
			return nil, err
		}
		out[i] = resolved
	}
	return out, nil
}

func hasRemoteMediaScheme(reference string) bool {
	lower := strings.ToLower(reference)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "data:")
}

// progressNotifier reports a waiting tool call's progress when the client sent a progress token.
func progressNotifier(req *mcp.CallToolRequest) generationProgress {
	if req == nil || req.Params == nil || req.Session == nil {
		return nil
	}
	token := req.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	return func(ctx context.Context, id string, elapsed time.Duration) {
		err := req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
			ProgressToken: token,
			Progress:      elapsed.Seconds(),
			Message:       "still being made (" + id + ")",
		})
		if err != nil {
			log.Printf("%s: progress notification failed: %v", ServerName, err)
		}
	}
}

func startMediaGeneration(ctx context.Context, jobs *generationManager, kind, outputDir string, run generationRun, notify generationProgress) (*mcp.CallToolResult, generationToolOutput, error) {
	start, err := jobs.Start(ctx, kind, outputDir, run, notify)
	if err != nil {
		return nil, generationToolOutput{}, err
	}
	if start.Pending {
		out := generationToolOutput{Status: "pending", ID: start.ID}
		return textResult(stillGoingText(start.Meta, start.ID)), out, nil
	}
	out := generationToolOutput{Status: "completed", Text: start.Result.Text, Files: start.Result.Files}
	return textResult(completedGenerationText(start.Result)), out, nil
}

// stillGoingText follows Magpie internal/imagemcp/imagemcp.go (stillGoing) at commit
// 74563e10410e4e3fe3a90cad4f06fc2f5ea38707, replacing the project folder with the configured
// output directory.
func stillGoingText(meta generationMeta, id string) string {
	what := "image"
	if meta.Kind == "video" {
		what = "video"
	}
	where := "the configured output directory"
	if meta.OutputDir != "" {
		where += " " + meta.OutputDir
	}
	elapsed := int(time.Since(meta.Started) / time.Second)
	return fmt.Sprintf("The %s is still being made (%d s so far; it can take a few minutes). It goes on without this call and will be saved in %s unless path said where. Don't ask for it again: call generation_result with id %q to wait for it and get its path.\n", what, elapsed, where, id)
}

func waitGeneration(ctx context.Context, req *mcp.CallToolRequest, jobs *generationManager, input generationResultInput) (*mcp.CallToolResult, generationToolOutput, error) {
	if strings.TrimSpace(input.ID) == "" {
		return nil, generationToolOutput{}, errors.New("generation_result needs an id")
	}
	result, meta, pending, err := jobs.Wait(ctx, input.ID, progressNotifier(req))
	var resumable *ResumableGenerationError
	if errors.As(err, &resumable) {
		return nil, generationToolOutput{}, fmt.Errorf("%v; it is still being made: call generation_result with id %q again to wait for it", err, input.ID)
	}
	if err != nil {
		return nil, generationToolOutput{}, err
	}
	if pending {
		out := generationToolOutput{Status: "pending", ID: input.ID}
		return textResult(stillGoingText(meta, input.ID)), out, nil
	}
	out := generationToolOutput{Status: "completed", ID: input.ID, Text: result.Text, Files: result.Files}
	return textResult(completedGenerationText(result)), out, nil
}

func completedGenerationText(result GenerationResult) string {
	if result.Kind == "video" {
		return completedVideoText(result)
	}
	return completedImageText(result)
}

// completedImageText follows Magpie internal/imagemcp/imagemcp.go at commit
// 74563e10410e4e3fe3a90cad4f06fc2f5ea38707.
func completedImageText(result GenerationResult) string {
	var b strings.Builder
	if len(result.Files) == 0 {
		b.WriteString("Generation completed without a saved file.")
	} else {
		fmt.Fprintf(&b, "Generated with %s, saved to:\n", result.Model)
		for _, path := range result.Files {
			fmt.Fprintf(&b, "- %s\n", path)
		}
		b.WriteString(PixelsSaid(result.Pixels, result.Tier))
	}
	for _, reason := range result.NotSaved {
		fmt.Fprintf(&b, "Not saved: %s\n", reason)
	}
	if result.RevisedPrompt != "" {
		fmt.Fprintf(&b, "The model drew from this prompt: %s\n", result.RevisedPrompt)
	}
	if text := strings.TrimSpace(result.Text); text != "" {
		fmt.Fprintf(&b, "The model said: %s\n", text)
	}
	return b.String()
}
