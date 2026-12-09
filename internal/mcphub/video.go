package mcphub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ByteTrue/byspace/internal/mcphub/config"
	"github.com/ByteTrue/byspace/internal/mcphub/video"
)

// Adapted from Satchel's internal/mcpserver/server.go (generate_video) and internal/cli/video.go
// (the video adapter).

// defaultVideoWait bounds one wait on a vendor's video task. When it runs out the task keeps
// rendering and generation_result resumes it by id.
const defaultVideoWait = 10 * time.Minute

var generateVideoSchema = json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string","description":"What happens in the video: the subject, its motion, the camera."},"seconds":{"type":["integer","number","string"],"description":"Length in whole seconds (1-15). Default: the model's (about 8)."},"size":{"type":"string","description":"An aspect ratio (16:9, 9:16, 1:1, 4:3, 3:4, 3:2, 2:3) or WIDTHxHEIGHT (1280x720; its shorter side picks 480p, 720p or 1080p). Default: the model's."},"image":{"type":"string","description":"An image to animate, the video's first frame: a local path or public HTTP(S) URL."},"reference_images":{"type":"array","items":{"type":"string"},"description":"Images the video's subjects are drawn from: local paths or public HTTP(S) URLs."},"path":{"type":"string","description":"Where to save the MP4: a file or folder, relative to the MCP process's working directory or absolute; never overwritten."}},"required":["prompt"]}`)

// VideoSeconds decodes generate_video's seconds as Magpie does: a whole number, a whole-number
// float or a numeric string. A malformed value is kept as Err so the tool answers with Magpie's
// exact message.
type VideoSeconds struct {
	Value int
	Set   bool
	Err   error
}

func (seconds *VideoSeconds) UnmarshalJSON(data []byte) error {
	*seconds = VideoSeconds{}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	switch number := value.(type) {
	case nil:
		return nil
	case float64:
		seconds.Set = true
		if number < 1 || number > 15 || number != math.Trunc(number) {
			seconds.Err = fmt.Errorf("seconds is a whole number from 1 to 15, not %v", number)
			return nil
		}
		seconds.Value = int(number)
	case string:
		trimmed := strings.TrimSpace(number)
		if trimmed == "" {
			return nil
		}
		seconds.Set = true
		parsed, err := strconv.Atoi(trimmed)
		if err != nil || parsed < 1 || parsed > 15 {
			seconds.Err = fmt.Errorf("seconds is a whole number from 1 to 15, not %q", number)
			return nil
		}
		seconds.Value = parsed
	default:
		seconds.Set = true
		seconds.Err = fmt.Errorf("seconds is a whole number from 1 to 15, not %v", number)
	}
	return nil
}

// VideoInput is generate_video's arguments. None of them selects a vendor, model or credential:
// those come from the Hub config alone.
type VideoInput struct {
	Prompt          string       `json:"prompt"`
	Seconds         VideoSeconds `json:"seconds,omitempty"`
	Size            string       `json:"size,omitempty"`
	Image           string       `json:"image,omitempty"`
	ReferenceImages []string     `json:"reference_images,omitempty"`
	Path            string       `json:"path,omitempty"`
}

func (s *Server) addVideoTool(server *mcp.Server, jobs *generationManager) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "generate_video",
		Title: "Generate video",
		Description: "Generate a short video from a text prompt, optionally starting from an image to animate, with the video model configured in BySpace's MCP Hub settings. " +
			"It takes from ten seconds to a few minutes; the answer is the saved mp4 path, or, when it is not ready within about 20 seconds, an id to wait on with generation_result. " +
			"Describe the subject, the motion and the camera: what moves, how, and what the shot is.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: boolPointer(false), OpenWorldHint: boolPointer(true)},
		InputSchema: generateVideoSchema,
	}, func(ctx context.Context, req *mcp.CallToolRequest, input VideoInput) (*mcp.CallToolResult, generationToolOutput, error) {
		return s.startVideo(ctx, req, jobs, input)
	})
}

// startVideo reads the video settings for this call and checks the arguments before anything
// runs, so a setup or argument error answers at once instead of from the task.
func (s *Server) startVideo(ctx context.Context, req *mcp.CallToolRequest, jobs *generationManager, input VideoInput) (*mcp.CallToolResult, generationToolOutput, error) {
	input.Prompt = strings.TrimSpace(input.Prompt)
	if input.Prompt == "" {
		return nil, generationToolOutput{}, errors.New("generate_video needs a prompt")
	}
	if input.Seconds.Err != nil {
		return nil, generationToolOutput{}, input.Seconds.Err
	}
	cfg, err := config.Load(s.home)
	if err != nil {
		return nil, generationToolOutput{}, err
	}
	route, err := config.ResolveVideo(cfg)
	if err != nil {
		return nil, generationToolOutput{}, err
	}
	references, err := resolveMediaPaths(input.ReferenceImages)
	if err != nil {
		return nil, generationToolOutput{}, err
	}
	first, err := resolveMediaPaths([]string{input.Image})
	if err != nil {
		return nil, generationToolOutput{}, err
	}
	target, err := GenerationTarget(route.OutputDir, input.Path, input.Prompt, ".mp4", 0, 1)
	if err != nil {
		return nil, generationToolOutput{}, err
	}
	outputDir := route.OutputDir
	if outputDir == "" {
		// A path was given, so the target names the directory to report while waiting.
		outputDir = filepath.Dir(target)
	}
	wait := s.videoWait
	return startMediaGeneration(ctx, jobs, "video", outputDir, func(ctx context.Context) (GenerationResult, error) {
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return GenerationResult{}, err
		}
		task, err := video.Start(ctx, video.Vendor{
			API: route.API, BaseURL: route.BaseURL, APIKey: route.APIKey,
			Model: route.Model, Headers: route.Headers,
		}, video.Request{
			Prompt: input.Prompt, Seconds: input.Seconds.Value, Size: input.Size,
			Image: first[0], ReferenceImages: references,
		})
		if err != nil {
			return GenerationResult{}, err
		}
		return waitVideoTask(ctx, videoWaiter{
			task: task, wait: wait, target: target, outputDir: outputDir,
			requestedPath: input.Path, prompt: input.Prompt, model: route.Model, seconds: input.Seconds.Value,
		})
	}, progressNotifier(req))
}

// videoWaiter is one video task and where its MP4 goes.
type videoWaiter struct {
	task          *video.Task
	wait          time.Duration
	target        string
	outputDir     string
	requestedPath string
	prompt        string
	model         string
	seconds       int
}

// waitVideoTask waits one bounded budget for the task. A target taken meanwhile moves to the
// next free name; a cancelled call cancels the vendor task; a spent budget leaves the task
// running and resumable by id.
func waitVideoTask(ctx context.Context, w videoWaiter) (GenerationResult, error) {
	for {
		waitCtx, cancel := context.WithTimeout(ctx, w.wait)
		result, err := w.task.Wait(waitCtx, w.target)
		cancel()
		if errors.Is(err, os.ErrExist) {
			if w.target, err = GenerationTarget(w.outputDir, w.requestedPath, w.prompt, ".mp4", 0, 1); err != nil {
				return GenerationResult{}, err
			}
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				_ = w.task.Cancel(context.Background())
				return GenerationResult{}, ctx.Err()
			}
			var pending *video.PendingError
			if errors.As(err, &pending) {
				// The vendor's own id is not what generation_result takes, so the error names it
				// as the vendor task; waitGeneration adds the Hub's id.
				return GenerationResult{}, &ResumableGenerationError{
					Err: fmt.Errorf("the video (vendor task %s) wasn't ready after %s", pending.ID, pending.Waited.Round(time.Second)),
					Resume: func(resumeCtx context.Context) (GenerationResult, error) {
						return waitVideoTask(resumeCtx, w)
					},
				}
			}
			return GenerationResult{}, err
		}
		return GenerationResult{Kind: "video", Files: []string{result.Path}, Model: w.model, Seconds: w.seconds}, nil
	}
}

// completedVideoText follows Magpie internal/imagemcp/imagemcp.go at commit
// 74563e10410e4e3fe3a90cad4f06fc2f5ea38707.
func completedVideoText(result GenerationResult) string {
	if len(result.Files) == 0 {
		return "Generation completed without a saved file."
	}
	length := ""
	if result.Seconds > 0 {
		length = strconv.Itoa(result.Seconds) + "-second "
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Generated a %svideo with %s, saved to:\n", length, result.Model)
	for _, path := range result.Files {
		fmt.Fprintf(&b, "- %s\n", path)
	}
	if text := strings.TrimSpace(result.Text); text != "" {
		fmt.Fprintf(&b, "The model said: %s\n", text)
	}
	return b.String()
}
