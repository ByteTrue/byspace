package msp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("BYSPACE_MSP_BLOCK_STDIN") == "1" {
		runBlockedMSPHelper()
		return
	}
	if os.Getenv("BYSPACE_MSP_HELPER") == "1" {
		runMSPHelper()
		return
	}
	os.Exit(m.Run())
}

func runMSPHelper() {
	var serverRequestParent any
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
		if method == "server/request" {
			serverRequestParent = id
			_, _ = fmt.Fprintln(os.Stdout, `{"jsonrpc":"2.0","id":"server-1","method":"client/callback"}`)
			continue
		}
		if stringID, ok := id.(string); ok && stringID == "server-1" && serverRequestParent != nil {
			_, _ = fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%v,"result":{"ok":true}}`+"\n", serverRequestParent)
			serverRequestParent = nil
			continue
		}
		if !hasID {
			continue
		}
		if method == "never" {
			continue
		}
		if method == "structured-error" {
			_, _ = fmt.Fprintf(os.Stdout, `{"jsonrpc":"2.0","id":%v,"error":{"code":-32001,"message":"overloaded","data":{"retryAfter":3}}}`+"\n", id)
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
		if os.Getenv("BYSPACE_MSP_STRING_ID") == "1" {
			id = fmt.Sprint(id)
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
		fmt.Println(string(out))
	}
}

func TestConnectionInitializeAndRequest(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MSP_HELPER=1")
	c, err := Start(LaunchOptions{Command: os.Args[0], Args: []string{"-test.run", "^$"}, Env: env})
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

func TestConnectionAnswersServerRequestsWithStringIdentity(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MSP_HELPER=1")
	c, err := Start(LaunchOptions{Command: os.Args[0], Args: []string{"-test.run", "^$"}, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err = c.Request(ctx, "server/request", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionTimeoutRemovesPendingRequest(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MSP_HELPER=1")
	c, err := Start(LaunchOptions{Command: os.Args[0], Args: []string{"-test.run", "^$"}, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := c.Request(ctx, "never", nil); err == nil {
		t.Fatal("request without response succeeded")
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	if _, err := c.Request(ctx2, "account/read", nil); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionPreservesStructuredResponseError(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MSP_HELPER=1")
	c, err := Start(LaunchOptions{Command: os.Args[0], Args: []string{"-test.run", "^$"}, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, err = c.Request(context.Background(), "structured-error", nil)
	var response *ResponseError
	if !errors.As(err, &response) || response.Code != -32001 || response.Data["retryAfter"] != float64(3) {
		t.Fatalf("error=%#v", err)
	}
}

func TestConnectionAcceptsStringResponseIdentity(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MSP_HELPER=1", "BYSPACE_MSP_STRING_ID=1")
	c, err := Start(LaunchOptions{Command: os.Args[0], Args: []string{"-test.run", "^$"}, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := c.Request(ctx, "account/read", nil); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionDispatchesServerRequest(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MSP_HELPER=1")
	c, err := Start(LaunchOptions{Command: os.Args[0], Args: []string{"-test.run", "^$"}, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	called := make(chan struct{}, 1)
	c.OnRequest(func(method string, params any) (any, error) {
		if method != "client/callback" {
			t.Fatalf("method=%s", method)
		}
		called <- struct{}{}
		return map[string]any{"accepted": true}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := c.Request(ctx, "server/request", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-called:
	case <-ctx.Done():
		t.Fatal("server request handler was not called")
	}
}
