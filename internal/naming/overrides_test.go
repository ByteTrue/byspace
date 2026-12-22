package naming

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A repository whose byspace.json says "use conventional commits with a scope" expects every generated commit
// message to follow it.
func TestReadProjectOverrides(t *testing.T) {
	dir := t.TempDir()
	body := `{
		"metadataGeneration": {
			"commitMessage": {"instructions": "  Use conventional commits with a scope.  "},
			"title": {"instructions": "   "},
			"pullRequest": {"other": 1}
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "byspace.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	overrides := ReadProjectOverrides(dir)
	if got := overrides.Style(ArtifactCommitMessage); got != "Use conventional commits with a scope." {
		t.Fatalf("commitMessage = %q", got)
	}
	// A blank instruction is no instruction: falling back to the default is right, and an empty override would
	// otherwise delete the style block entirely.
	if got := overrides.Style(ArtifactTitle); got != "" {
		t.Fatalf("title = %q", got)
	}
	if got := overrides.Style(ArtifactPullRequest); got != "" {
		t.Fatalf("pullRequest = %q", got)
	}
}

// A project without the setting is the common case and must not cost an error path.
func TestReadProjectOverridesMissing(t *testing.T) {
	for name, body := range map[string]string{
		"absent":           "",
		"broken":           "{not json",
		"no-section":       `{"setup": "npm ci"}`,
		"empty-generation": `{"metadataGeneration": {}}`,
	} {
		dir := t.TempDir()
		if body != "" {
			if err := os.WriteFile(filepath.Join(dir, "byspace.json"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := ReadProjectOverrides(dir); got != nil {
			t.Fatalf("%s = %+v", name, got)
		}
	}
}

// Replacement rather than appending: two conflicting instructions are reconciled inconsistently by the model.
func TestStylePromptReplacesStyle(t *testing.T) {
	custom := stylePrompt(Prompt, "Use conventional commits.", seedMarker)
	if !strings.Contains(custom, "Use conventional commits.") {
		t.Fatalf("override missing: %q", custom)
	}
	// The material stays last, so the model does not read the seed then an instruction.
	if !strings.HasSuffix(strings.TrimSpace(custom), "Material:") {
		t.Fatalf("material is not last: %q", custom[:80])
	}
	// The contract survives: only the style is overridable.
	if !strings.Contains(custom, "Reply with a single JSON object") {
		t.Fatal("the contract was dropped")
	}

	// No override leaves the prompt untouched.
	if got := stylePrompt(Prompt, "", seedMarker); got != Prompt {
		t.Fatal("the prompt changed without an override")
	}
	if got := stylePrompt(Prompt, "   ", seedMarker); got != Prompt {
		t.Fatal("a blank override changed the prompt")
	}
}

// The commit and PR prompts use their own marker.
func TestStylePromptCommitMarker(t *testing.T) {
	custom := stylePrompt(CommitMessagePrompt, "Conventional commits.", skipMarker)
	if !strings.Contains(custom, "Conventional commits.") {
		t.Fatalf("override missing: %q", custom)
	}
	if !strings.HasSuffix(strings.TrimSpace(custom), "Diff:") {
		t.Fatalf("diff is not last: %q", custom[len(custom)-30:])
	}
}

func TestApplyStyle(t *testing.T) {
	if got := applyStyle("default", ""); got != "default" {
		t.Fatalf("got %q", got)
	}
	if got := applyStyle("default", "  custom  "); got != "custom" {
		t.Fatalf("got %q", got)
	}
}

// Host instructions ride in every metadata prompt, with wording that tells the model how they
// relate to a project override, and the material stays last either way.
func TestHostInstructionsInEveryPrompt(t *testing.T) {
	overrides := ProjectOverrides{
		ArtifactTitle:         "Project title style.",
		ArtifactCommitMessage: "Project commit style.",
		ArtifactPullRequest:   "Project PR style.",
	}
	cases := []struct {
		name      string
		prompt    string
		marker    string
		withProj  string
		host      string
		wantLabel string
	}{
		{
			name:      "title without project override",
			prompt:    TitlePrompt(nil, "Write in Simplified Chinese."),
			marker:    "Material:",
			host:      "Write in Simplified Chinese.",
			wantLabel: "Additional instructions:",
		},
		{
			name:      "title with project override",
			prompt:    TitlePrompt(overrides, "Write in Simplified Chinese."),
			marker:    "Material:",
			withProj:  "Project style:\nProject title style.",
			host:      "Write in Simplified Chinese.",
			wantLabel: "Additional host instructions (follow these too, unless the style above says otherwise):",
		},
		{
			name:      "commit without project override",
			prompt:    CommitPrompt(nil, "Keep subjects short."),
			marker:    "Diff:",
			host:      "Keep subjects short.",
			wantLabel: "Additional instructions:",
		},
		{
			name:      "pull request with project override",
			prompt:    PullRequestPrompt(overrides, "Keep subjects short."),
			marker:    "Diff:",
			withProj:  "Project style:\nProject PR style.",
			host:      "Keep subjects short.",
			wantLabel: "Additional host instructions (follow these too, unless the style above says otherwise):",
		},
	}
	for _, tc := range cases {
		if !strings.Contains(tc.prompt, tc.wantLabel+"\n"+tc.host) {
			t.Errorf("%s: missing host block: %q", tc.name, tc.prompt)
		}
		if tc.withProj != "" && !strings.Contains(tc.prompt, tc.withProj) {
			t.Errorf("%s: missing project block: %q", tc.name, tc.prompt)
		}
		trimmed := strings.TrimSpace(tc.prompt)
		if !strings.HasSuffix(trimmed, tc.marker) {
			t.Errorf("%s: material is not last: %q", tc.name, tc.prompt[len(tc.prompt)-40:])
		}
	}
	if got := TitlePrompt(nil, "   "); got != Prompt {
		t.Fatal("blank host instructions changed the prompt")
	}
}
