package daemon

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/local"
)

func TestOwnerPipeBoundary(t *testing.T) {
	home := t.TempDir()
	ln, err := local.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	req := request{Action: "restart", Home: home}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	size := 1024
	for size < len(b) {
		size *= 2
	}
	req.WorkerInstance = strings.Repeat("x", size-len(b))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(2 * time.Second))
		var got request
		if err := json.NewDecoder(io.LimitReader(c, 4096)).Decode(&got); err != nil {
			done <- err
			return
		}
		done <- json.NewEncoder(c).Encode(result{"action": got.Action})
	}()
	data, err := exchange(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if data["action"] != "restart" {
		t.Fatal(data)
	}
}
