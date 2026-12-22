// Package opencodefixture supplies a controlled native executable for ownership tests.
// It never reads provider configuration, runs tools, or contacts another service.
package opencodefixture

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"
)

func Main() {
	version := os.Getenv("BYSPACE_TEST_NATIVE_VERSION")
	if path := os.Getenv("BYSPACE_TEST_NATIVE_LOG"); path != "" {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			os.Exit(36)
		}
		err = json.NewEncoder(file).Encode(os.Args[3:])
		_ = file.Close()
		if err != nil {
			os.Exit(37)
		}
	}
	dir := os.Getenv("BYSPACE_TEST_NATIVE_TREE")
	if os.Getenv("BYSPACE_TEST_NATIVE_CHILD") == "1" {
		release := hold(filepath.Join(dir, "child.lock"))
		defer release()
		for {
			time.Sleep(time.Hour)
		}
	}
	args := os.Args[3:]
	if raw := os.Getenv("BYSPACE_TEST_NATIVE_PREFIX"); raw != "" {
		var prefix []string
		if json.Unmarshal([]byte(raw), &prefix) != nil || len(args) < len(prefix) || !reflect.DeepEqual(args[:len(prefix)], prefix) {
			os.Exit(38)
		}
		args = args[len(prefix):]
	}
	if os.Getenv("BYSPACE_TEST_NATIVE_EXPECT_SCOPED") == "1" {
		if os.Getenv("BYSPACE_TEST_NATIVE_REQUIRED") != "resolved" {
			os.Exit(39)
		}
		if _, exists := os.LookupEnv("BYSPACE_TEST_NATIVE_REMOVED"); exists {
			os.Exit(39)
		}
	}
	if reflect.DeepEqual(args, []string{"--version"}) {
		switch os.Getenv("BYSPACE_TEST_NATIVE_VERSION_BEHAVIOR") {
		case "legacy":
			fmt.Fprintln(os.Stderr, "private-version-diagnostic")
			os.Exit(2)
		case "unsupported":
			fmt.Println("3.0.0")
			return
		case "old":
			fmt.Println("2.0.9")
			return
		}
		fmt.Println(version + ".0.29")
		return
	}
	want := []string{"serve", "--port"}
	if version == "2" {
		want = []string{"serve", "--hostname", "127.0.0.1", "--port", "0"}
	}
	if version == "1" {
		if len(args) != 3 || !reflect.DeepEqual(args[:2], want) {
			os.Exit(21)
		}
	} else if !reflect.DeepEqual(args, want) {
		os.Exit(22)
	}
	if os.Getenv("BYSPACE_TEST_NATIVE_RESPONSE") == "exit" {
		fmt.Fprintln(os.Stderr, "private-startup-diagnostic")
		os.Exit(26)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:"+args[len(args)-1])
	if err != nil {
		os.Exit(23)
	}
	password := os.Getenv("OPENCODE_PASSWORD")
	if version == "2" && (len(password) < 32 || password == "host-secret" || password == "configured-secret" || os.Getenv("OPENCODE_SERVER_PASSWORD") != "") {
		os.Exit(24)
	}
	if dir != "" {
		release := hold(filepath.Join(dir, "root.lock"))
		defer release()
		executable, err := os.Executable()
		if err != nil || !filepath.IsAbs(executable) {
			os.Exit(30)
		}
		info, err := os.Stat(executable)
		if err != nil || !info.Mode().IsRegular() {
			os.Exit(31)
		}
		for _, arg := range os.Args[1:3] {
			if strings.TrimSpace(arg) == "" {
				os.Exit(32)
			}
		}
		child := proc.Command(executable, os.Args[1:3]...)
		child.Env = append(os.Environ(), "BYSPACE_TEST_NATIVE_CHILD=1")
		if err := child.Start(); err != nil {
			os.Exit(33)
		}
		go func() { _ = child.Wait() }()
		waitFile(filepath.Join(dir, "child.lock.ready"))
		go func() { waitFile(filepath.Join(dir, "exit-root")); os.Exit(42) }()
	}
	if file := os.Getenv("BYSPACE_TEST_NATIVE_STARTED"); file != "" {
		writeFile(file)
	}
	if file := os.Getenv("BYSPACE_TEST_NATIVE_READY_GATE"); file != "" {
		waitFile(file)
	}
	signal := os.Getenv("BYSPACE_TEST_NATIVE_SIGNAL")
	if signal == "stall" {
		for {
			time.Sleep(time.Hour)
		}
	}
	if version == "2" {
		line := "server listening on http://" + listener.Addr().String() + "\n"
		switch signal {
		case "stderr":
			fmt.Fprint(os.Stderr, line)
		case "wrong-host":
			fmt.Println("server listening on http://localhost:" + strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))
		case "partial":
			fmt.Print(strings.TrimSpace(line))
		default:
			fmt.Print(password + "\n") // Output containing secrets must never reach diagnostics.
			fmt.Print(line)
		}
	}
	var mu sync.Mutex
	next := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if version == "2" {
			user, pass, ok := r.BasicAuth()
			if !ok || user != "opencode" || pass != password {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		if dir != "" {
			file := filepath.Join(dir, "request-"+strings.ReplaceAll(strings.Trim(r.URL.Path, "/"), "/", "-"))
			writeFile(file)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/info":
			if version != "2" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			switch os.Getenv("BYSPACE_TEST_NATIVE_RESPONSE") {
			case "exit-on-info":
				os.Exit(26)
			case "401":
				w.WriteHeader(http.StatusUnauthorized)
				return
			case "404":
				w.WriteHeader(http.StatusNotFound)
				return
			case "invalid":
				fmt.Fprint(w, password)
				return
			case "wrong-version":
				fmt.Fprint(w, `{"version":"1.0.0","pid":1}`)
				return
			case "redirect":
				http.Redirect(w, r, "/api/redirected", http.StatusFound)
				return
			}
			fallthrough
		case "/api/redirected":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "2.0.29", "pid": os.Getpid(), "urls": []string{}, "paths": map[string]string{"tmp": os.TempDir()}})
		case "/api/model":
			fmt.Fprint(w, `[{"providerID":"fixture","id":"native","name":"Native fixture model","enabled":true}]`)
		case "/api/provider":
			fmt.Fprint(w, `{"fixture":{}}`)
		case "/api/agent", "/agent":
			fmt.Fprint(w, `[]`)
		case "/config":
			fmt.Fprint(w, `{}`)
		case "/provider":
			fmt.Fprint(w, `{"all":[{"id":"fixture","models":{"native":{"name":"Native fixture model"}}}],"connected":["fixture"]}`)
		case "/experimental/session":
			fmt.Fprint(w, `[{"id":"session-1","title":"Native fixture session"}]`)
		case "/session", "/api/session":
			if r.Method == http.MethodPost {
				mu.Lock()
				next++
				id := next
				mu.Unlock()
				if dir != "" {
					writeFile(filepath.Join(dir, fmt.Sprintf("session-%d", id)))
				}
				fmt.Fprintf(w, `{"id":"session-%d"}`, id)
			} else {
				fmt.Fprint(w, `[{"id":"session-1","title":"Native fixture session"}]`)
			}
		case "/event", "/api/event":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, ": connected\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			if strings.HasSuffix(r.URL.Path, "/environment") {
				var input struct {
					Variables map[string]string `json:"variables"`
				}
				if json.NewDecoder(r.Body).Decode(&input) != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				id := input.Variables["BYSPACE_AGENT_ID"]
				if dir != "" && (id == "one" || id == "two") {
					writeFile(filepath.Join(dir, "bound-"+id))
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}
			http.NotFound(w, r)
		}
	})
	_ = http.Serve(listener, handler)
}

func writeFile(path string) {
	if err := os.WriteFile(path, nil, 0600); err != nil {
		os.Exit(34)
	}
}
func waitFile(path string) {
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}
