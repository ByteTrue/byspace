package pi

import (
	"os"
	"strings"
	"testing"
)

// A tool-less session must be enforced by the extension, never by prompt wording: the active
// tool set is emptied and every tool call is blocked, including calls made from inside a script.
func TestWriteIntegrationExtensionDisablesEveryTool(t *testing.T) {
	path, cleanup, err := WriteIntegrationExtension(ExtensionOptions{DisableTools: true})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	source := string(body)
	for _, want := range []string{
		"setActiveTools([])",
		`pi.on("tool_call"`,
		"block: true",
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("tool-less extension is missing %q", want)
		}
	}
}

// An operator override replaces the generated extension, so it would replace the guard too:
// a tool-less session must refuse it rather than run unguarded.
func TestWriteIntegrationExtensionRefusesOverrideWhenToolsAreDisabled(t *testing.T) {
	override := t.TempDir() + "/custom.mjs"
	if err := os.WriteFile(override, []byte("export default () => {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BYSPACE_PI_EXTENSION_PATH", override)

	if _, _, err := WriteIntegrationExtension(ExtensionOptions{DisableTools: true}); err == nil {
		t.Fatal("a tool-less session accepted an extension override that carries no guard")
	}
}

// Ordinary sessions keep every tool.
func TestWriteIntegrationExtensionKeepsToolsByDefault(t *testing.T) {
	path, cleanup, err := WriteIntegrationExtension(ExtensionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	body, _ := os.ReadFile(path)
	if strings.Contains(string(body), `pi.on("tool_call"`) || strings.Contains(string(body), "setActiveTools([])") {
		t.Fatal("an ordinary session must not have its tools disabled")
	}
}
