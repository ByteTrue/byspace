package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCodexPromptArguments(t *testing.T) {
	for _, tc := range []struct{ body, args, want string }{
		{"$1/$2 $NAME costs $$5, all: $ARGUMENTS, $MISSING", "one NAME=n two", "one/two n costs $5, all: one NAME=n two, $MISSING"},
		{"$$ARGUMENTS $$1 $$NAME $9|$NAME_SUFFIX", "first NAME=value", "$ARGUMENTS $1 $NAME |$NAME_SUFFIX"},
		{"$1 - $LABEL. $ARGUMENTS", "'$LABEL' LABEL=\"a b\"", "$LABEL - a b. '$LABEL' LABEL=\"a b\""},
		{"$1 $2 $3", "C:\\work 'a\\nb' \"x\\\"z\"", "C:\\work a\nb x\"z"},
	} {
		if got := expandPrompt(tc.body, tc.args); got != tc.want {
			t.Errorf("%q -> %q, want %q", tc.body, got, tc.want)
		}
	}
}

func TestCodexPromptScope(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	if err := os.Mkdir(filepath.Join(home, "prompts"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "private.md"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "prompts", "sample.md"), []byte("---\r\ndescription: test\r\n---\r\n/keep $1"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../private", "..\\private", "sample:stream", "missing"} {
		if _, ok := promptBody("", name); ok {
			t.Fatal(name)
		}
	}
	if _, ok := promptBody(t.TempDir(), "sample"); ok {
		t.Fatal("selected profile used ambient home")
	}
	proc := codexProcess{}
	if got, _ := proc.resolveUserText("", "/prompts:sample 'two words'", true); got != "/keep two words" {
		t.Fatal(got)
	}
}
