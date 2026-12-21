package sdk

import (
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/ByteTrue/byspace/internal/agent/imageout"
)

// PromptImages owns local image hints for one live provider session. Files outlive turns and
// model changes, but never the session. A private, random root prevents different sessions
// from sharing content-addressed paths. Providers must close it after their process stops.
type PromptImages struct {
	mu     sync.Mutex
	dir    string
	closed bool
}

func (p *PromptImages) Prepare(message string, images []ImageContent, native bool) (string, []ImageContent) {
	if len(images) == 0 {
		return message, nil
	}
	if native {
		blocks := make([]ImageContent, 0, len(images))
		for _, image := range images {
			image.Type = "image"
			if image.MimeType == "" {
				image.MimeType = "image/png"
			}
			blocks = append(blocks, image)
		}
		return message, blocks
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	parts := make([]string, 0, len(images)+1)
	if message != "" {
		parts = append(parts, message)
	}
	for _, image := range images {
		path, err := p.materialize(image)
		if err != nil {
			parts = append(parts, fmt.Sprintf("[Image attachment omitted: failed to write local file (%v)]", err))
		} else {
			parts = append(parts, "[Image available at: "+path+"]")
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

func (p *PromptImages) materialize(image ImageContent) (string, error) {
	if p.closed {
		return "", fmt.Errorf("provider session is closed")
	}
	if p.dir == "" {
		dir, err := os.MkdirTemp("", "byspace-prompt-images-")
		if err != nil {
			return "", err
		}
		p.dir = dir
	}
	mimeType := image.MimeType
	if mimeType == "" {
		mimeType = "image/png"
	}
	return imageout.Materialize(p.dir, image.Data, mimeType)
}

func (p *PromptImages) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	if p.dir == "" {
		return nil
	}
	err := os.RemoveAll(p.dir)
	if err == nil {
		p.dir = ""
	}
	return err
}
