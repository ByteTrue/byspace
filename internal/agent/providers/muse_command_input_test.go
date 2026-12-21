package providers

import (
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"testing"
)

func TestMuseTurnInputMapsKnownSkill(t *testing.T) {
	input, display := museTurnInput("/review src", []sdk.SlashCommand{{Name: "review", Kind: "skill"}})
	if input["type"] != "skill" || input["selector"] != "review" || input["arguments"] != "src" || display != "/review src" {
		t.Fatalf("input=%v display=%q", input, display)
	}
}
