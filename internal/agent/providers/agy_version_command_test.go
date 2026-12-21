package providers

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ByteTrue/byspace/internal/providercommand"
)

func TestAGYVersionCommandProcess(t *testing.T) {
	if os.Getenv("AGY_VERSION_COMMAND_FIXTURE") != "1" {
		return
	}
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		os.Exit(90)
	}
	args = args[1:]
	file, err := os.OpenFile(os.Getenv("AGY_VERSION_COMMAND_RECORD"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(91)
	}
	_ = json.NewEncoder(file).Encode(args)
	_ = file.Close()
	if !reflect.DeepEqual(args, []string{"--profile", "acp", "--version"}) {
		os.Exit(92)
	}
	fmt.Print("1.5.14")
	os.Exit(0)
}

func TestAGYVersionRetainsACPProfileValue(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(executable)
	if err != nil || !filepath.IsAbs(executable) || !info.Mode().IsRegular() {
		t.Fatalf("invalid controlled executable %q: %v", executable, err)
	}
	cwd := t.TempDir()
	record := filepath.Join(cwd, "argv.jsonl")
	argv := []string{executable, "-test.run=^TestAGYVersionCommandProcess$", "--", "--profile", "acp", "acp", "--session-label", "acp"}
	if _, err := providercommand.Parse(argv); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "AGY_VERSION_COMMAND_FIXTURE=1", "AGY_VERSION_COMMAND_RECORD="+record)
	for i := 0; i < 2; i++ {
		version, err := checkAgyVersion(t.Context(), argv[0], argv[1:], env, cwd)
		if err != nil || version != "1.5.14" {
			t.Fatalf("AGY version = %q, %v", version, err)
		}
	}
	data, err := os.ReadFile(record)
	if err != nil || string(data) != "[\"--profile\",\"acp\",\"--version\"]\n" {
		t.Fatalf("AGY version argv/cache = %s, %v", data, err)
	}
}
