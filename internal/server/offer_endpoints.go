package server

import (
	"net"
	"strings"
)

func isUnspecifiedHost(host string) bool {
	trimmed := strings.Trim(strings.TrimSpace(host), "[]")
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsUnspecified()
}

// IsWildcardListenHost reports whether a listen address means "every interface".
func IsWildcardListenHost(host string) bool {
	return isUnspecifiedHost(host)
}

// IsLoopbackHost reports whether a listen address is the loopback interface.
func IsLoopbackHost(host string) bool {
	trimmed := strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}
