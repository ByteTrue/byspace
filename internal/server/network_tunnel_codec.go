package server

import (
	"encoding/binary"
	"errors"
	"fmt"
	"unicode/utf8"
)

const (
	networkTunnelProtocolVersion            = 1
	networkTunnelHeaderBytes                = 16
	networkTunnelMaxDataPayloadBytes        = 64 * 1024
	networkTunnelDefaultInitialStreamWindow = 512 * 1024
	networkTunnelDefaultInitialConnWindow   = 4 * 1024 * 1024
	networkTunnelMaxConcurrentStreams       = 256
	networkTunnelMaxHostBytes               = 1024
	networkTunnelMaxCloseMessageBytes       = 1024
	networkTunnelMaxPingPayloadBytes        = 64
)

const (
	tunnelFrameOpen uint8 = 1 + iota
	tunnelFrameOpened
	tunnelFrameData
	tunnelFrameWindowUpdate
	tunnelFrameHalfClose
	tunnelFrameClose
	tunnelFramePing
	tunnelFramePong
)

const (
	tunnelCloseNormal uint16 = iota
	tunnelCloseRemoteClosed
	tunnelCloseConnectRefused
	tunnelCloseHostUnreachable
	tunnelCloseDNSFailed
	tunnelClosePolicyDenied
	tunnelCloseTimeout
	tunnelCloseStreamLimitExceeded
	tunnelCloseFlowControlError
	tunnelCloseProtocolError
	tunnelCloseInternalError
	tunnelCloseReset
)

type networkTunnelCodecError struct {
	code    string
	message string
}

func (e *networkTunnelCodecError) Error() string { return e.message }
func (e *networkTunnelCodecError) Code() string  { return e.code }

func newTunnelCodecError(code, format string, args ...any) *networkTunnelCodecError {
	return &networkTunnelCodecError{code: code, message: fmt.Sprintf(format, args...)}
}

type decodedNetworkTunnelFrame struct {
	Type               string
	StreamID           uint32
	Host               string
	Port               uint16
	Flags              uint16
	Data               []byte
	CreditBytes        uint32
	InitialWindowBytes uint32
	Reason             uint16
	Message            string
	Payload            []byte
}

type networkTunnelFrame struct {
	Type               string
	StreamID           uint32
	Host               string
	Port               int
	Flags              uint16
	Data               []byte
	CreditBytes        uint32
	InitialWindowBytes uint32
	Reason             uint16
	Message            string
	Payload            []byte
}

func tunnelHeader(frameType uint8, flags uint16, streamID, payloadLength uint32) []byte {
	out := make([]byte, networkTunnelHeaderBytes+payloadLength)
	out[0] = networkTunnelProtocolVersion
	out[1] = frameType
	binary.BigEndian.PutUint16(out[2:4], flags)
	binary.BigEndian.PutUint32(out[4:8], streamID)
	binary.BigEndian.PutUint32(out[8:12], payloadLength)
	binary.BigEndian.PutUint32(out[12:16], 0)
	return out
}

func isValidTunnelCloseReason(reason uint16) bool {
	return reason <= tunnelCloseReset
}

func encodeNetworkTunnelFrame(frame networkTunnelFrame) ([]byte, error) {
	flags := frame.Flags
	if frame.Type == "open" {
		if frame.StreamID == 0 {
			return nil, newTunnelCodecError("invalid_stream_id", "Stream frame requires streamId >= 1")
		}
		if frame.Port < 1 || frame.Port > 0xffff {
			return nil, newTunnelCodecError("invalid_payload", "Invalid port: %d", frame.Port)
		}
		hostBytes := []byte(frame.Host)
		if len(hostBytes) == 0 || len(hostBytes) > networkTunnelMaxHostBytes {
			return nil, newTunnelCodecError("invalid_payload", "Invalid host length: %d", len(hostBytes))
		}
		payloadLength := uint32(4 + len(hostBytes))
		out := tunnelHeader(tunnelFrameOpen, flags, frame.StreamID, payloadLength)
		binary.BigEndian.PutUint16(out[networkTunnelHeaderBytes:], uint16(frame.Port))
		binary.BigEndian.PutUint16(out[networkTunnelHeaderBytes+2:], uint16(len(hostBytes)))
		copy(out[networkTunnelHeaderBytes+4:], hostBytes)
		return out, nil
	}
	if frame.Type == "opened" {
		if frame.StreamID == 0 {
			return nil, newTunnelCodecError("invalid_stream_id", "Stream frame requires streamId >= 1")
		}
		out := tunnelHeader(tunnelFrameOpened, flags, frame.StreamID, 4)
		binary.BigEndian.PutUint32(out[networkTunnelHeaderBytes:], frame.InitialWindowBytes)
		return out, nil
	}
	if frame.Type == "data" {
		if frame.StreamID == 0 {
			return nil, newTunnelCodecError("invalid_stream_id", "Stream frame requires streamId >= 1")
		}
		if len(frame.Data) > networkTunnelMaxDataPayloadBytes {
			return nil, newTunnelCodecError("payload_too_large", "Data payload %d exceeds max %d", len(frame.Data), networkTunnelMaxDataPayloadBytes)
		}
		out := tunnelHeader(tunnelFrameData, flags, frame.StreamID, uint32(len(frame.Data)))
		copy(out[networkTunnelHeaderBytes:], frame.Data)
		return out, nil
	}
	if frame.Type == "window_update" {
		if frame.CreditBytes == 0 {
			return nil, newTunnelCodecError("invalid_payload", "WindowUpdate creditBytes must be > 0")
		}
		out := tunnelHeader(tunnelFrameWindowUpdate, flags, frame.StreamID, 4)
		binary.BigEndian.PutUint32(out[networkTunnelHeaderBytes:], frame.CreditBytes)
		return out, nil
	}
	if frame.Type == "half_close" {
		if frame.StreamID == 0 {
			return nil, newTunnelCodecError("invalid_stream_id", "Stream frame requires streamId >= 1")
		}
		return tunnelHeader(tunnelFrameHalfClose, flags, frame.StreamID, 0), nil
	}
	if frame.Type == "close" {
		if frame.StreamID == 0 {
			return nil, newTunnelCodecError("invalid_stream_id", "Stream frame requires streamId >= 1")
		}
		if !isValidTunnelCloseReason(frame.Reason) {
			return nil, newTunnelCodecError("invalid_payload", "Invalid close reason: %d", frame.Reason)
		}
		messageBytes := []byte(frame.Message)
		if len(messageBytes) > networkTunnelMaxCloseMessageBytes {
			return nil, newTunnelCodecError("payload_too_large", "Close message length %d exceeds max %d", len(messageBytes), networkTunnelMaxCloseMessageBytes)
		}
		payloadLength := uint32(2 + len(messageBytes))
		out := tunnelHeader(tunnelFrameClose, flags, frame.StreamID, payloadLength)
		binary.BigEndian.PutUint16(out[networkTunnelHeaderBytes:], frame.Reason)
		copy(out[networkTunnelHeaderBytes+2:], messageBytes)
		return out, nil
	}
	if frame.Type == "ping" || frame.Type == "pong" {
		if len(frame.Payload) > networkTunnelMaxPingPayloadBytes {
			return nil, newTunnelCodecError("payload_too_large", "%s payload length %d exceeds max %d", frame.Type, len(frame.Payload), networkTunnelMaxPingPayloadBytes)
		}
		frameType := uint8(tunnelFramePing)
		if frame.Type == "pong" {
			frameType = tunnelFramePong
		}
		out := tunnelHeader(frameType, flags, 0, uint32(len(frame.Payload)))
		copy(out[networkTunnelHeaderBytes:], frame.Payload)
		return out, nil
	}
	return nil, errors.New("unknown frame type")
}

func decodeNetworkTunnelFrame(bytes []byte) (decodedNetworkTunnelFrame, error) {
	if len(bytes) < networkTunnelHeaderBytes {
		return decodedNetworkTunnelFrame{}, newTunnelCodecError("truncated_header", "Expected at least %d bytes, got %d", networkTunnelHeaderBytes, len(bytes))
	}
	version := bytes[0]
	if version != networkTunnelProtocolVersion {
		return decodedNetworkTunnelFrame{}, newTunnelCodecError("unsupported_version", "Unsupported network tunnel protocol version: %d", version)
	}
	frameType := bytes[1]
	flags := binary.BigEndian.Uint16(bytes[2:4])
	streamID := binary.BigEndian.Uint32(bytes[4:8])
	payloadLength := binary.BigEndian.Uint32(bytes[8:12])
	reserved := binary.BigEndian.Uint32(bytes[12:16])
	if reserved != 0 {
		return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_reserved", "Reserved header bits must be 0")
	}
	actualPayloadLength := uint32(len(bytes) - networkTunnelHeaderBytes)
	if payloadLength != actualPayloadLength {
		return decodedNetworkTunnelFrame{}, newTunnelCodecError("length_mismatch", "Header payloadLength %d does not match buffer payload length %d", payloadLength, actualPayloadLength)
	}
	payload := bytes[networkTunnelHeaderBytes:]
	decodeUTF8 := func(value []byte, label string) (string, error) {
		if !utf8.Valid(value) {
			return "", newTunnelCodecError("invalid_utf8", "Invalid UTF-8 in %s", label)
		}
		return string(value), nil
	}
	switch frameType {
	case tunnelFrameOpen:
		if streamID == 0 {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_stream_id", "Open requires streamId >= 1")
		}
		if payloadLength < 4 {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_payload", "Open payload too short")
		}
		port := binary.BigEndian.Uint16(payload[0:2])
		hostLength := int(binary.BigEndian.Uint16(payload[2:4]))
		if port < 1 {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_payload", "Invalid Open port: %d", port)
		}
		if hostLength == 0 || hostLength > networkTunnelMaxHostBytes {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_payload", "Invalid Open host length: %d", hostLength)
		}
		if int(payloadLength) != 4+hostLength {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_payload", "Open payload length %d does not match host length %d", payloadLength, hostLength)
		}
		host, err := decodeUTF8(payload[4:4+hostLength], "Open host")
		if err != nil {
			return decodedNetworkTunnelFrame{}, err
		}
		return decodedNetworkTunnelFrame{Type: "open", StreamID: streamID, Host: host, Port: port, Flags: flags}, nil
	case tunnelFrameOpened:
		if streamID == 0 {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_stream_id", "Opened requires streamId >= 1")
		}
		if payloadLength != 4 {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_payload", "Opened payload must be 4 bytes")
		}
		return decodedNetworkTunnelFrame{Type: "opened", StreamID: streamID, InitialWindowBytes: binary.BigEndian.Uint32(payload), Flags: flags}, nil
	case tunnelFrameData:
		if streamID == 0 {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_stream_id", "Data requires streamId >= 1")
		}
		if payloadLength > networkTunnelMaxDataPayloadBytes {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("payload_too_large", "Data payload %d exceeds max %d", payloadLength, networkTunnelMaxDataPayloadBytes)
		}
		dataCopy := append([]byte(nil), payload...)
		return decodedNetworkTunnelFrame{Type: "data", StreamID: streamID, Data: dataCopy, Flags: flags}, nil
	case tunnelFrameWindowUpdate:
		if payloadLength != 4 {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_payload", "WindowUpdate payload must be 4 bytes")
		}
		credit := binary.BigEndian.Uint32(payload)
		if credit == 0 {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_payload", "WindowUpdate creditBytes must be > 0")
		}
		return decodedNetworkTunnelFrame{Type: "window_update", StreamID: streamID, CreditBytes: credit, Flags: flags}, nil
	case tunnelFrameHalfClose:
		if streamID == 0 {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_stream_id", "HalfClose requires streamId >= 1")
		}
		if payloadLength != 0 {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_payload", "HalfClose payload must be empty")
		}
		return decodedNetworkTunnelFrame{Type: "half_close", StreamID: streamID, Flags: flags}, nil
	case tunnelFrameClose:
		if streamID == 0 {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_stream_id", "Close requires streamId >= 1")
		}
		if payloadLength < 2 {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_payload", "Close payload too short")
		}
		if int(payloadLength)-2 > networkTunnelMaxCloseMessageBytes {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("payload_too_large", "Close message exceeds max %d bytes", networkTunnelMaxCloseMessageBytes)
		}
		reason := binary.BigEndian.Uint16(payload[0:2])
		if !isValidTunnelCloseReason(reason) {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_payload", "Unknown close reason: %d", reason)
		}
		if payloadLength == 2 {
			return decodedNetworkTunnelFrame{Type: "close", StreamID: streamID, Reason: reason, Flags: flags}, nil
		}
		message, err := decodeUTF8(payload[2:], "Close message")
		if err != nil {
			return decodedNetworkTunnelFrame{}, err
		}
		return decodedNetworkTunnelFrame{Type: "close", StreamID: streamID, Reason: reason, Message: message, Flags: flags}, nil
	case tunnelFramePing, tunnelFramePong:
		if streamID != 0 {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("invalid_stream_id", "ping/pong requires streamId === 0")
		}
		if payloadLength > networkTunnelMaxPingPayloadBytes {
			return decodedNetworkTunnelFrame{}, newTunnelCodecError("payload_too_large", "ping/pong payload exceeds max %d bytes", networkTunnelMaxPingPayloadBytes)
		}
		kind := "ping"
		if frameType == tunnelFramePong {
			kind = "pong"
		}
		return decodedNetworkTunnelFrame{Type: kind, Payload: append([]byte(nil), payload...), Flags: flags}, nil
	default:
		return decodedNetworkTunnelFrame{}, newTunnelCodecError("unknown_frame_type", "Unknown network tunnel frame type: %d", frameType)
	}
}
