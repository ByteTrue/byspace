package pi

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestPiCompactUsesDedicatedRPC(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("spawns /bin/sh")
	}
	tmp := t.TempDir()
	capture := filepath.Join(tmp, "requests.jsonl")
	fakePi := filepath.Join(tmp, "fake-pi.sh")
	script := `#!/bin/sh
while IFS= read -r line; do
  printf '%s
' "$line" >> "$CAPTURE"
  case "$line" in
    *'"id":"req_1"'*) echo '{"type":"response","id":"req_1","command":"compact","success":true,"data":{"summary":"keep the migration decisions"}}' ;;
    *) echo '{"type":"response","id":"req_2","command":"compact","success":true,"data":{"summary":"plain summary"}}' ;;
  esac
done
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sess, err := StartSession(LaunchOptions{
		Command: fakePi,
		Cwd:     tmp,
		Env:     append(os.Environ(), "CAPTURE="+capture),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	summary, err := sess.CompactWithSummary(ctx, "keep the migration decisions")
	if err != nil || summary != "keep the migration decisions" {
		t.Fatalf("compact summary = %q, err = %v", summary, err)
	}
	if err := sess.Compact(ctx, ""); err != nil {
		t.Fatal(err)
	}

	file, err := os.Open(capture)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var requests []map[string]any
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var request map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, request)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 2 {
		t.Fatalf("compact requests = %d, want 2: %+v", len(requests), requests)
	}
	if requests[0]["type"] != "compact" || requests[0]["customInstructions"] != "keep the migration decisions" {
		t.Fatalf("custom compact request = %+v", requests[0])
	}
	if requests[1]["type"] != "compact" {
		t.Fatalf("plain compact request = %+v", requests[1])
	}
	if _, present := requests[1]["customInstructions"]; present {
		t.Fatalf("empty instructions must be omitted: %+v", requests[1])
	}
}
