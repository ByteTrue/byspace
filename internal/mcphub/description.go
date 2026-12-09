package mcphub

import (
	"strings"

	"github.com/ByteTrue/byspace/internal/mcphub/config"
)

// Description summarizes the enabled capabilities and the requests that call for them. It is
// the Hub's one-liner wherever a harness shows one: the first instruction line, the server
// info's description, and the connect entry's description. Image mentions videos only when a
// video vendor is configured.
func Description(cfg *config.Config) string {
	capabilities := cfg.Capabilities
	var parts []string
	if capabilities.Vision {
		parts = append(parts, "Vision: read screenshots, error dialogs, charts, diagrams and photos when you can't see images.")
	}
	if capabilities.Image {
		if cfg.Video.Configured() {
			parts = append(parts, "Image: generate images and videos.")
		} else {
			parts = append(parts, "Image: generate images.")
		}
	}
	if capabilities.WebSearch {
		parts = append(parts, "Web search: news, current events, latest releases, documentation, and anything after your training cutoff; read web pages by URL.")
	}
	if len(parts) == 0 {
		return "No capabilities are enabled; turn them on in BySpace's MCP Hub settings."
	}
	return strings.Join(parts, " ")
}
