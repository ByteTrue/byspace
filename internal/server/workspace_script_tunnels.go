package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

func scriptTunnelExposureID(workspaceID, scriptName string) string {
	return "service:" + workspaceID + ":" + scriptName
}

func workspaceScriptTunnelSlug(scriptName string) string {
	slug := strings.ToLower(strings.TrimSpace(scriptName))
	var b strings.Builder
	for _, r := range slug {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if b.Len() > 0 && b.String()[b.Len()-1] != '-' {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "service"
	}
	if len(out) > 63 {
		out = out[:63]
	}
	return out
}

func (s *Server) scriptTunnelSnapshot(workspaceID, scriptName string) map[string]any {
	if s.tunnelManager == nil {
		return nil
	}
	exposure := s.tunnelManager.getExposure(scriptTunnelExposureID(workspaceID, scriptName))
	if exposure == nil {
		return nil
	}
	return map[string]any{
		"exposureId": exposure["id"],
		"providerId": exposure["providerId"],
		"state":      exposure["state"],
		"url":        exposure["url"],
		"stability":  exposure["stability"],
		"detail":     exposure["detail"],
		"error":      exposure["error"],
	}
}

func (s *Server) closeWorkspaceScriptTunnel(workspaceID, scriptName string) {
	if s.tunnelManager == nil {
		return
	}
	s.tunnelManager.closeExposure(context.Background(), scriptTunnelExposureID(workspaceID, scriptName))
}

func (s *Server) closeWorkspaceScriptTunnelForTerminal(workspaceID, scriptName, terminalID string) {
	if s.tunnelManager == nil {
		return
	}
	s.tunnelManager.closeExposureOwned(context.Background(), scriptTunnelExposureID(workspaceID, scriptName), terminalID)
}

func (s *Server) closeWorkspaceServiceTunnels(workspaceID string) error {
	if s.tunnelManager == nil {
		return nil
	}
	// A timeout leaves the close job with the manager. Keep the checkout
	// until every service in this workspace has actually stopped.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var shutdownErr error
	prefix := "service:" + workspaceID + ":"
	for _, exposure := range s.tunnelManager.listExposures() {
		id, _ := exposure["id"].(string)
		if strings.HasPrefix(id, prefix) {
			_, err := s.tunnelManager.closeExposure(ctx, id)
			shutdownErr = errors.Join(shutdownErr, err)
		}
	}
	return shutdownErr
}

func (s *Server) openWorkspaceScriptTunnel(ctx context.Context, workspaceID, scriptName, providerID string) (map[string]any, error) {
	if s.tunnelManager == nil {
		return nil, fmt.Errorf("Tunnels are unavailable")
	}
	entry := s.workspaceScriptSnapshot(workspaceID, scriptName)
	if entry == nil {
		return nil, fmt.Errorf("script %q is not running", scriptName)
	}
	lifecycle, _ := entry["lifecycle"].(string)
	if lifecycle != "running" {
		return nil, fmt.Errorf("script %q is not running", scriptName)
	}
	port := anyInt(entry["port"])
	if port <= 0 {
		return nil, fmt.Errorf("script %q has no service port", scriptName)
	}
	conn, dialErr := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprintf("%d", port)), time.Second)
	if dialErr != nil {
		return nil, fmt.Errorf("script %q is not reachable on port %d", scriptName, port)
	}
	_ = conn.Close()
	exposureID := scriptTunnelExposureID(workspaceID, scriptName)
	if s.tunnelManager.getExposure(exposureID) != nil {
		return nil, fmt.Errorf("script %q already has an open tunnel", scriptName)
	}
	terminalID, _ := entry["terminalId"].(string)
	_, err := s.tunnelManager.openAndWaitOwned(ctx, struct {
		providerID string
		host       string
		port       int
		id         string
		label      string
		slug       string
	}{
		providerID: providerID, host: "127.0.0.1", port: port, id: exposureID,
		label: scriptName, slug: workspaceScriptTunnelSlug(scriptName),
	}, terminalID, 30*time.Second)
	if err != nil {
		return nil, fmt.Errorf("%s", err.message)
	}
	s.broadcastScriptStatus(workspaceID)
	return s.workspaceScriptSnapshot(workspaceID, scriptName), nil
}
