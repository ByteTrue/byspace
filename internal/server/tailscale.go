package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/ByteTrue/byspace/internal/daemon"
	protocoldto "github.com/ByteTrue/byspace/internal/protocol/protocoldto"
)

// SetListeners attaches the daemon's extra-listener controller. The process entry point calls
// this after binding the main listener; tests and embedded servers may leave it nil.
func (s *Server) SetListeners(listeners *daemon.DaemonListeners) {
	s.mu.Lock()
	s.listeners = listeners
	s.mu.Unlock()
}

func (s *Server) tailscaleNetwork() daemon.TailscaleNetwork {
	s.mu.Lock()
	getter := s.getTailscaleNetwork
	s.mu.Unlock()
	if getter != nil {
		return getter()
	}
	return daemon.InspectTailscaleNetwork()
}

func (s *Server) isTailscaleEndpoint(localEndpoint string) bool {
	if strings.TrimSpace(localEndpoint) == "" {
		return false
	}
	network := s.tailscaleNetwork()
	if s.listeners != nil {
		// The controller's getter is the same one the server uses; classify against the snapshot.
		return daemon.IsTailscaleEndpoint(localEndpoint, network)
	}
	return daemon.IsTailscaleEndpoint(localEndpoint, network)
}

func (s *Server) listenerOverridden() bool {
	return strings.TrimSpace(os.Getenv("BYSPACE_LISTEN")) != ""
}

func (s *Server) fallbackListenValue() string {
	if persisted := s.store.PersistedListenAddr(); persisted != "" {
		return persisted
	}
	return strings.TrimSpace(s.listenAddr)
}

func (s *Server) fallbackListenerSnapshots(listen string, main daemon.ListenTarget, network daemon.TailscaleNetwork) []daemon.ListenerSnapshot {
	parts, err := daemon.SplitListen(listen)
	if err != nil || len(parts) < 2 || main.Kind != "tcp" {
		return nil
	}
	out := make([]daemon.ListenerSnapshot, 0, len(parts)-1)
	for _, raw := range parts[1:] {
		target, parseErr := daemon.ParseExtraListenAddress(raw)
		if parseErr != nil {
			continue
		}
		state := "listening"
		if daemon.IsTailscaleListener(target, network) {
			state = "waiting"
			for _, address := range network.Addresses {
				if address == target.Host {
					state = "listening"
					break
				}
			}
		}
		out = append(out, daemon.ListenerSnapshot{Address: raw, State: state})
	}
	return out
}

func (s *Server) listenerStatus(localEndpoint string, forceRefresh bool) daemon.ListenerStatus {
	s.mu.Lock()
	listeners := s.listeners
	s.mu.Unlock()
	if listeners != nil {
		if forceRefresh {
			return listeners.RefreshStatus(localEndpoint)
		}
		return listeners.Status(localEndpoint)
	}
	network := s.tailscaleNetwork()
	persisted := s.fallbackListenValue()
	main := daemon.ListenTarget{}
	if parts, err := daemon.SplitListen(persisted); err == nil {
		if target, parseErr := daemon.ParseListenTarget(parts[0]); parseErr == nil {
			main = target
		}
	}
	extras := s.fallbackListenerSnapshots(persisted, main, network)
	return daemon.DescribeListenStatus(
		persisted,
		main,
		network,
		extras,
		s.listenerOverridden(),
		localEndpoint,
	)
}

func (s *Server) listenerStatusPayload(localEndpoint string, forceRefresh bool) (map[string]any, []map[string]any) {
	status := s.listenerStatus(localEndpoint, forceRefresh)
	return status.Tailscale, status.ExtraListeners
}

func (s *Server) sinkLocalEndpoint(sink frameSink) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sinkLocalEndpoints == nil {
		return ""
	}
	return s.sinkLocalEndpoints[sink]
}

func (s *Server) handleDaemonTailscaleSet(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req protocoldto.DaemonTailscaleSetRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestId, "requestType": "daemon.tailscale.set.request",
			"code": "invalid_request", "error": "Invalid Tailscale request",
		})
		return
	}
	if !generatedRequestTypeMatches(req.Type, "daemon.tailscale.set.request") {
		return
	}
	confirmed := derefBool(req.Confirmed)
	sendErr := func(message string) {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestId, "requestType": "daemon.tailscale.set.request",
			"code": "handler_error", "error": message,
		})
	}

	s.tailscaleSetMu.Lock()
	defer s.tailscaleSetMu.Unlock()
	localEndpoint := s.sinkLocalEndpoint(sink)
	persisted := s.store.PersistedListenAddr()
	s.mu.Lock()
	listeners := s.listeners
	s.mu.Unlock()

	var plan daemon.TailscaleChangePlan
	var err error
	if listeners != nil {
		plan, err = listeners.PrepareTailscaleChange(persisted, req.Enabled, localEndpoint, confirmed)
	} else {
		network := s.tailscaleNetwork()
		startup := strings.TrimSpace(s.listenAddr)
		effective := persisted
		if effective == "" {
			effective = startup
		}
		main := daemon.ListenTarget{}
		if parts, splitErr := daemon.SplitListen(effective); splitErr == nil {
			if target, parseErr := daemon.ParseListenTarget(parts[0]); parseErr == nil {
				main = target
			}
		}
		extras := s.fallbackListenerSnapshots(effective, main, network)
		plan, err = daemon.PlanTailscaleChange(
			startup, persisted, main, network, s.listenerOverridden(), false,
			extras, localEndpoint, req.Enabled, confirmed,
		)
	}
	if err != nil {
		sendErr(err.Error())
		return
	}
	if plan.ConfirmationRequired {
		tailscale, extraListeners := s.listenerStatusPayload(localEndpoint, true)
		_ = s.sendSessionMsg(ctx, sink, "daemon.tailscale.set.response", map[string]any{
			"requestId":            req.RequestId,
			"confirmationRequired": true,
			"tailscale":            tailscale,
			"extraListeners":       extraListeners,
		})
		return
	}
	if _, saveErr := s.store.SaveDaemonConfigChecked(map[string]any{"listen": plan.Listen}); saveErr != nil {
		sendErr(saveErr.Error())
		return
	}
	if listeners != nil {
		listeners.ApplyPlan(plan)
	}
	tailscale, extraListeners := s.listenerStatusPayload(localEndpoint, true)
	_ = s.sendSessionMsg(ctx, sink, "daemon.tailscale.set.response", map[string]any{
		"requestId":            req.RequestId,
		"confirmationRequired": false,
		"tailscale":            tailscale,
		"extraListeners":       extraListeners,
	})
}

func (s *Server) localEndpointFromHTTPRequest(r *http.Request) string {
	if addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		return addr.String()
	}
	return ""
}
