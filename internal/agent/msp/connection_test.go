package msp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("BYSPACE_MSP_HELPER") == "1" {
		runMSPHelper()
		return
	}
	os.Exit(m.Run())
}

func runMSPHelper() {
	s := bufio.NewScanner(os.Stdin)
	for s.Scan() {
		var f map[string]any
		if json.Unmarshal(s.Bytes(), &f) != nil {
			continue
		}
		id, hasID := f["id"]
		method, _ := f["method"].(string)
		if method == "initialized" {
			continue
		}
		if !hasID {
			continue
		}
		result := map[string]any{}
		if method == "initialize" {
			result = map[string]any{"schema": map[string]any{"fingerprint": "test"}}
		} else if method == "account/read" {
			result = map[string]any{"state": "loggedIn"}
		} else {
			result = map[string]any{"echo": method}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
		fmt.Println(string(out))
	}
}

func TestConnectionInitializeAndRequest(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MSP_HELPER=1")
	c, err := Start(os.Args[0], []string{"-test.run", "^$"}, "", env)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	raw, err := c.Request(ctx, "account/read", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "loggedIn") {
		t.Fatalf("response=%s", raw)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}
