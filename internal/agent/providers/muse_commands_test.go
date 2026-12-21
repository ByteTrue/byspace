package providers

import (
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"testing"
)

func TestMuseCommandsIncludeCompactAndSkills(t *testing.T) {
	s := &MuseSession{commands: []sdk.SlashCommand{{Name: "compact"}, {Name: "review", Kind: "skill"}}}
	if len(s.commands) != 2 || s.commands[1].Kind != "skill" {
		t.Fatalf("commands=%v", s.commands)
	}
}
