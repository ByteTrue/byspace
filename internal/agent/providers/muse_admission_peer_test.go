package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/msp"
)

func runMuseAdmissionPeer() {
	log, err := os.OpenFile(os.Getenv("BYSPACE_MUSE_ADMISSION_LOG"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		panic(err)
	}
	defer log.Close()
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	var first map[string]any
	attempts := 0
	for {
		var request map[string]any
		if err := decoder.Decode(&request); err != nil {
			if err == io.EOF {
				return
			}
			panic(err)
		}
		result := map[string]any{}
		switch request["method"] {
		case "initialize":
			result["schema"] = map[string]any{"fingerprint": "admission-peer"}
		case "initialized":
			if os.Getenv("BYSPACE_MUSE_ADMISSION_MODE") == "blocked" {
				if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "fixture/blocked", "params": map[string]any{}}); err != nil {
					panic(err)
				}
				for {
					time.Sleep(time.Hour)
				}
			}
			continue
		case "userInput/cancel":
			if err := json.NewEncoder(log).Encode(request); err != nil {
				panic(err)
			}
			params := request["params"].(map[string]any)
			if !museUUIDv7.MatchString(museString(params["commandId"])) {
				panic("permission command requires UUIDv7")
			}
			if os.Getenv("BYSPACE_MUSE_ADMISSION_MODE") == "silent" {
				continue
			}
			attempts++
			if attempts == 1 {
				first = request
				continue
			}
			if !reflect.DeepEqual(first["params"], params) {
				panic("retry changed command identity or payload")
			}
			if attempts == 2 {
				// The first request timed out. Its delayed ACK must not complete the retry.
				if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": first["id"], "result": map[string]any{"commandId": params["commandId"], "status": "accepted"}}); err != nil {
					panic(err)
				}
				result = map[string]any{"commandId": "wrong-command", "status": "accepted"}
			} else {
				result = map[string]any{"commandId": params["commandId"], "status": "accepted"}
			}
		default:
			panic(fmt.Sprintf("unexpected native request %v", request["method"]))
		}
		if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": result}); err != nil {
			panic(err)
		}
	}
}

func startMuseAdmissionPeer(t *testing.T, mode string) (*msp.Connection, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	log := filepath.Join(cwd, "requests.jsonl")
	conn, err := msp.Start(msp.LaunchOptions{Command: exe, Args: []string{"-test.run", "^$"}, Cwd: cwd, Env: append(os.Environ(), "BYSPACE_MUSE_ADMISSION_PEER=1", "BYSPACE_MUSE_ADMISSION_MODE="+mode, "BYSPACE_MUSE_ADMISSION_LOG="+log)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	blocked := make(chan struct{})
	conn.OnNotification(func(method string, _ any) {
		if method == "fixture/blocked" {
			close(blocked)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := conn.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if mode == "blocked" {
		select {
		case <-blocked:
		case <-ctx.Done():
			t.Fatal("peer did not stop reading stdin")
		}
	}
	return conn, log
}

func readMuseAdmissionRequests(t *testing.T, path string) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var requests []map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	for {
		var request map[string]any
		if err := decoder.Decode(&request); err != nil {
			if err == io.EOF {
				return requests
			}
			t.Fatal(err)
		}
		requests = append(requests, request)
	}
}

func TestMuseNativePermissionWithoutACKIsBounded(t *testing.T) {
	conn, log := startMuseAdmissionPeer(t, "silent")
	s := &MuseSession{id: "m", conn: conn, pendingQuestions: map[string]map[string]any{"q": {"userInputId": "q"}}}
	if err := s.RespondToPermission("q", map[string]any{"behavior": "deny"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("missing ACK result=%v", err)
	}
	if len(s.PendingPermissions()) != 1 {
		t.Fatal("timeout discarded pending prompt")
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if requests := readMuseAdmissionRequests(t, log); len(requests) != 1 {
		t.Fatalf("ambiguous timeout retried automatically: %v", requests)
	}
}

func TestMuseNativeLateACKCannotAdmitRetryWithWrongIdentity(t *testing.T) {
	conn, log := startMuseAdmissionPeer(t, "late")
	s := &MuseSession{id: "m", conn: conn, pendingQuestions: map[string]map[string]any{"q": {"userInputId": "q"}}}
	response := map[string]any{"behavior": "deny", "message": "user declined"}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := s.respondToPermission(ctx, "q", response); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("first admission=%v", err)
	}
	if err := s.RespondToPermission("q", response); err == nil || !strings.Contains(err.Error(), "invalid Muse command admission") {
		t.Fatalf("stale ACK admitted wrong command: %v", err)
	}
	if err := s.RespondToPermission("q", response); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	requests := readMuseAdmissionRequests(t, log)
	if len(requests) != 3 {
		t.Fatalf("native requests=%v", requests)
	}
	for _, request := range requests[1:] {
		if !reflect.DeepEqual(request["params"], requests[0]["params"]) || request["id"] == requests[0]["id"] {
			t.Fatalf("retry identities=%v", requests)
		}
	}
	if len(s.PendingPermissions()) != 1 {
		t.Fatal("admission closed prompt without native settlement")
	}
	if err := s.RespondToPermission("q", response); err == nil {
		t.Fatal("admitted response sent twice")
	}
}

type musePipeFiller struct{ started chan struct{} }

func (p *musePipeFiller) MarshalJSON() ([]byte, error) {
	close(p.started)
	return json.Marshal(map[string]any{"commandId": "018f0000-0000-7000-8000-000000000001", "sessionId": "m", "input": []any{map[string]any{"type": "text", "text": strings.Repeat("x", 8*1024*1024)}}})
}

func TestMusePermissionDeadlineIncludesBlockedPipeQueue(t *testing.T) {
	conn, log := startMuseAdmissionPeer(t, "blocked")
	s := &MuseSession{id: "m", conn: conn, pendingQuestions: map[string]map[string]any{"q": {"userInputId": "q"}}}
	filling, stopFill := context.WithCancel(t.Context())
	defer stopFill()
	filler := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		_, err := conn.Request(filling, "turn/start", &musePipeFiller{started: started})
		filler <- err
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("filler never acquired writer")
	}
	response := map[string]any{"behavior": "deny", "message": "declined"}
	answered := make(chan error, 1)
	go func() { answered <- s.RespondToPermission("q", response) }()
	select {
	case err := <-answered:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("queued permission result=%v", err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("permission exceeded its five-second deadline behind full pipe")
	}
	select {
	case err := <-filler:
		t.Fatalf("filler unexpectedly completed: %v", err)
	default:
	}
	if len(s.PendingPermissions()) != 1 {
		t.Fatal("write-queue deadline lost pending prompt")
	}
	commandID := s.pendingResponses["q"].params["commandId"]
	stopFill()
	select {
	case err := <-filler:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("filler error=%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled filler writer leaked")
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.RespondToPermission("q", response); err == nil {
		t.Fatal("closed transport admitted retry")
	}
	if s.pendingResponses["q"].params["commandId"] != commandID {
		t.Fatal("uncertain write-queue timeout changed command ID")
	}
	if requests := readMuseAdmissionRequests(t, log); len(requests) != 0 {
		t.Fatalf("peer read after deliberately stopping stdin: %v", requests)
	}
}
