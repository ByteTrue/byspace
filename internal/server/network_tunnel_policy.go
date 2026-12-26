package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
)

type resolvedTunnelAddress struct {
	Address string
	Family  int
}

type tunnelHostResolver func(ctx context.Context, host string) ([]resolvedTunnelAddress, error)

type tunnelDestinationResolution struct {
	OK        bool
	Addresses []resolvedTunnelAddress
	Port      int
	Code      string
	Message   string
}

var blockedTunnelMetadataHosts = map[string]bool{
	"metadata.google.internal": true,
	"metadata.goog":            true,
}

func defaultTunnelHostResolver(ctx context.Context, host string) ([]resolvedTunnelAddress, error) {
	records, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]resolvedTunnelAddress, 0, len(records))
	for _, record := range records {
		ip := record.IP
		family := 6
		if ip4 := ip.To4(); ip4 != nil {
			family = 4
			ip = ip4
		}
		out = append(out, resolvedTunnelAddress{Address: ip.String(), Family: family})
	}
	return out, nil
}

func stripTunnelIPv6Brackets(host string) string {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		return host[1 : len(host)-1]
	}
	return host
}

func normalizeTunnelHostname(host string) string {
	return strings.TrimRight(strings.ToLower(host), ".")
}

func isTunnelLocalhostName(normalized string) bool {
	return normalized == "localhost" || strings.HasSuffix(normalized, ".localhost")
}

func isBlockedTunnelMetadataHostname(normalized string) bool {
	return blockedTunnelMetadataHosts[normalized] ||
		strings.HasSuffix(normalized, ".metadata.google.internal") ||
		strings.HasSuffix(normalized, ".metadata.goog")
}

func isBlockedTunnelIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return true
	}
	if ip4.IsUnspecified() {
		return true
	}
	// 169.254.0.0/16 - link-local & cloud metadata.
	if ip4[0] == 169 && ip4[1] == 254 {
		return true
	}
	// 100.100.100.200 — Alibaba Cloud metadata.
	return ip4[0] == 100 && ip4[1] == 100 && ip4[2] == 100 && ip4[3] == 200
}

func isBlockedTunnelIPv6(ip net.IP) bool {
	ip16 := ip.To16()
	if ip16 == nil || ip.To4() != nil {
		return true
	}
	if ip.IsUnspecified() {
		return true
	}
	// fe80::/10 link-local.
	if ip16[0] == 0xfe && (ip16[1]&0xc0) == 0x80 {
		return true
	}
	// fd00:ec2::254 AWS IPv6 IMDSv2.
	aws := []byte{0xfd, 0x00, 0x0e, 0xc2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x02, 0x54}
	matches := true
	for i := range aws {
		if ip16[i] != aws[i] {
			matches = false
			break
		}
	}
	if matches {
		return true
	}
	// ::ffff:0:0/96 IPv4-mapped IPv6.
	mappedPrefix := []byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff}
	isMapped := true
	for i := range mappedPrefix {
		if ip16[i] != mappedPrefix[i] {
			isMapped = false
			break
		}
	}
	if isMapped {
		return isBlockedTunnelIPv4(net.IP(ip16[12:16]))
	}
	return false
}

func isBlockedTunnelIP(raw string) bool {
	unbracketed := stripTunnelIPv6Brackets(strings.TrimSpace(raw))
	if zone := strings.Index(unbracketed, "%"); zone >= 0 {
		unbracketed = unbracketed[:zone]
	}
	ip := net.ParseIP(unbracketed)
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		return isBlockedTunnelIPv4(ip4)
	}
	return isBlockedTunnelIPv6(ip)
}

func resolveHostnameTunnelAddresses(ctx context.Context, normalized string, resolveHost tunnelHostResolver) ([]resolvedTunnelAddress, string) {
	if resolveHost == nil {
		resolveHost = defaultTunnelHostResolver
	}
	resolved, err := resolveHost(ctx, normalized)
	if err == nil && len(resolved) > 0 {
		return resolved, ""
	}
	if isTunnelLocalhostName(normalized) {
		return []resolvedTunnelAddress{{Address: "127.0.0.1", Family: 4}}, ""
	}
	if err != nil {
		return nil, fmt.Sprintf("Failed to resolve %s: %s", normalized, err.Error())
	}
	return nil, fmt.Sprintf("No DNS records found for %s", normalized)
}

func resolveAndValidateTunnelDestination(ctx context.Context, rawHost string, port int, resolveHost tunnelHostResolver) tunnelDestinationResolution {
	if port < 1 || port > 65535 {
		return tunnelDestinationResolution{Code: "invalid_destination", Message: fmt.Sprintf("Invalid destination port: %d", port)}
	}
	trimmed := strings.TrimSpace(rawHost)
	if len(trimmed) == 0 || strings.ContainsRune(trimmed, 0) || strings.ContainsAny(trimmed, " \t\r\n") {
		return tunnelDestinationResolution{Code: "invalid_destination", Message: "Invalid destination host"}
	}
	unbracketed := stripTunnelIPv6Brackets(trimmed)
	parseHost := unbracketed
	if zone := strings.Index(parseHost, "%"); zone >= 0 {
		parseHost = parseHost[:zone]
	}
	if ip := net.ParseIP(parseHost); ip != nil {
		if isBlockedTunnelIP(unbracketed) {
			return tunnelDestinationResolution{
				Code:    "policy_denied",
				Message: fmt.Sprintf("Destination address is blocked by daemon tunnel policy: %s", unbracketed),
			}
		}
		family := 6
		if ip4 := ip.To4(); ip4 != nil {
			family = 4
			ip = ip4
		}
		return tunnelDestinationResolution{OK: true, Addresses: []resolvedTunnelAddress{{Address: ip.String(), Family: family}}, Port: port}
	}
	normalized := normalizeTunnelHostname(unbracketed)
	if isBlockedTunnelMetadataHostname(normalized) {
		return tunnelDestinationResolution{
			Code:    "policy_denied",
			Message: fmt.Sprintf("Destination hostname is blocked by daemon tunnel policy: %s", normalized),
		}
	}
	addresses, resolveErr := resolveHostnameTunnelAddresses(ctx, normalized, resolveHost)
	if resolveErr != "" {
		return tunnelDestinationResolution{Code: "dns_failed", Message: resolveErr}
	}
	for _, entry := range addresses {
		if isBlockedTunnelIP(entry.Address) {
			return tunnelDestinationResolution{
				Code:    "policy_denied",
				Message: fmt.Sprintf("Destination %s resolved to blocked address %s", normalized, entry.Address),
			}
		}
	}
	return tunnelDestinationResolution{OK: true, Addresses: addresses, Port: port}
}

var _ = errors.Is
