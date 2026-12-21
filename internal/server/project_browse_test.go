package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestProjectDirectoryBrowse(t *testing.T) {
	root := sandboxUserHome(t)
	srv, sink := directoryTestServer(t)
	for i := 0; i < 105; i++ {
		if err := os.MkdirAll(filepath.Join(root, fmt.Sprintf("app-%03d", i), "child"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "notes"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	type listing struct {
		Path        string
		Directories []string
		Error       *string
		RequestID   string
	}
	list := func(path string) listing {
		t.Helper()
		raw, err := json.Marshal(map[string]string{"type": "project.directory.list.request", "path": path, "requestId": "browse"})
		if err != nil {
			t.Fatal(err)
		}
		srv.handleSessionMessage(t.Context(), sink, raw)
		return lastSessionPayload[listing](t, sink, "project.directory.list.response")
	}
	home := list("~")
	if home.RequestID != "browse" || home.Path != root || home.Error != nil || !slices.Contains(home.Directories, "app-104") || slices.Contains(home.Directories, "notes") || slices.Contains(home.Directories, "child") {
		t.Fatalf("expected immediate folders without a search limit: %+v", home)
	}
	child := list(filepath.Join(root, "app-104"))
	if !slices.Equal(child.Directories, []string{"child"}) {
		t.Fatalf("nested listing: %+v", child)
	}
	if list(filepath.Join(root, "missing")).Error == nil {
		t.Fatal("unreadable directory reported as empty")
	}
}
