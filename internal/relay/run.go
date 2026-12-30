// Package relay joins BySpace clients and daemons on a single host.
// It never dials another service or terminates an end-to-end channel.
package relay

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// Run serves the foreground relay until ctx is canceled.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("byspace relay", flag.ContinueOnError)
	flags.SetOutput(stderr)
	listen := flags.String("listen", "127.0.0.1:8787", "loopback address of the relay (host:port)")
	allowed := make(origins)
	flags.Func("allow-origin", "allowed Web client origin (repeat for additional origins)", allowed.add)
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("usage: byspace relay [--listen host:port] [--allow-origin https://host]")
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil || !loopback(host) {
		return errors.New("relay --listen requires a loopback host:port")
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", *listen)
	if err != nil {
		return fmt.Errorf("relay: %w", err)
	}
	defer listener.Close()
	if !listener.Addr().(*net.TCPAddr).IP.IsLoopback() {
		return errors.New("relay listener must be local")
	}
	state := &relayServer{origins: allowed, sessions: make(map[route]*session)}
	defer state.stop()
	server := &http.Server{
		Handler:           state,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	if _, err := fmt.Fprintf(stdout, "Ready on http://%s\n", listener.Addr()); err != nil {
		return err
	}
	done := context.AfterFunc(ctx, func() { server.Close() })
	defer done()
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *relayServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/health" {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"ok"}`)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/ws" {
		if target, ok := admit(w, r); ok {
			s.upgrade(w, r, target)
		}
		return
	}
	http.NotFound(w, r)
}
