package daemon

import (
	"net"
	"net/http"
	"slices"
	"time"
)

// The worker loop owns this map. Additional binds can retry independently of
// readiness of the primary address and keep the same HTTP policy.
type listeners map[string]*http.Server

func (extra listeners) apply(addresses []string, h http.Handler) {
	for address, srv := range extra {
		if slices.Contains(addresses, address) {
			continue
		}
		if srv != nil {
			srv.Close()
		}
		delete(extra, address)
	}
	for _, addr := range addresses {
		if extra[addr] != nil {
			continue
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			extra[addr] = nil
			continue
		}
		srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
		extra[addr] = srv
		go srv.Serve(ln)
	}
}

func (extra listeners) status(addresses []string) []result {
	out := make([]result, 0, len(addresses))
	for _, addr := range addresses {
		state := "waiting"
		if extra[addr] != nil {
			state = "listening"
		}
		out = append(out, result{"address": addr, "state": state})
	}
	return out
}
