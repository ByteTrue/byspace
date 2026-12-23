package server

import (
	"bytes"
	"encoding/binary"
	"errors"
	"unicode/utf8"
)

const (
	hostRouteOpcode         = 0x40
	maxHostRouteIDBytes     = 256
	maxHostRouteHeaderBytes = 3 + maxHostRouteIDBytes
	maxWebSocketMessageSize = 32 * 1024 * 1024
	maxRoutedPayloadBytes   = maxWebSocketMessageSize - maxHostRouteHeaderBytes
)

func encodeHostRouteFrame(routeID string, payload []byte) ([]byte, error) {
	if len(routeID) == 0 || len(routeID) > maxHostRouteIDBytes {
		return nil, errors.New("Invalid host route ID")
	}
	if len(payload) > maxRoutedPayloadBytes {
		return nil, errors.New("Host frame is too large")
	}
	frame := make([]byte, 3+len(routeID)+len(payload))
	frame[0] = hostRouteOpcode
	binary.BigEndian.PutUint16(frame[1:3], uint16(len(routeID)))
	copy(frame[3:], routeID)
	copy(frame[3+len(routeID):], payload)
	return frame, nil
}

func decodeHostRouteFrame(raw []byte) (string, []byte, bool) {
	if len(raw) < 3 || raw[0] != hostRouteOpcode {
		return "", nil, false
	}
	length := int(binary.BigEndian.Uint16(raw[1:3]))
	if length == 0 || length > maxHostRouteIDBytes || len(raw) < 3+length {
		return "", nil, false
	}
	if len(raw)-3-length > maxRoutedPayloadBytes {
		return "", nil, false
	}
	idBytes := raw[3 : 3+length]
	if !utf8.Valid(idBytes) || bytes.ContainsRune(idBytes, 0) && false {
		return "", nil, false
	}
	return string(idBytes), raw[3+length:], true
}
