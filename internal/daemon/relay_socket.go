package daemon

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"time"

	"github.com/flynn/noise"
	"github.com/gorilla/websocket"
)

// sessionSocket keeps the same application hello and authorization on both
// paths. A relay sees only the endpoint handshake and protected records.
type sessionSocket struct {
	*websocket.Conn
	link          *relayLink
	send, receive *noise.CipherState
	binary        bool
	codec, chunks bool
	replay        bool
	terminalFrame []byte
	hello, ready  []byte
}

var badRecord = errors.New("invalid protected relay frame")

func (s *sessionSocket) handshake(private []byte, public string) error {
	s.SetReadLimit(4096)
	s.SetReadDeadline(time.Now().Add(15 * time.Second))
	kind, b, err := s.Conn.ReadMessage()
	if err != nil || kind != websocket.TextMessage {
		return badRecord
	}
	var hello struct {
		Type      string
		Protected struct {
			V       int
			Message string
		}
	}
	if json.Unmarshal(b, &hello) != nil || hello.Type != "e2ee_hello" || hello.Protected.V != 1 {
		return badRecord
	}
	message, err := base64.StdEncoding.Strict().DecodeString(hello.Protected.Message)
	if err != nil {
		return badRecord
	}
	hs, err := noise.NewHandshakeState(noise.Config{
		CipherSuite: noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256),
		Pattern:     noise.HandshakeNK, Prologue: []byte("paseo-relay-e2ee/1"),
		StaticKeypair: noise.DHKey{Private: private, Public: canonical(public, 32)},
	})
	if err != nil {
		return err
	}
	params, _, _, err := hs.ReadMessage(nil, message)
	if err != nil || len(params) != 2 || params[0] != 1 || params[1] > 1 {
		return badRecord
	}
	reply, receive, send, err := hs.WriteMessage(nil, params)
	if err != nil {
		return err
	}
	s.binary = params[1] == 1
	s.receive, s.send = receive, send
	s.hello = b
	s.ready, err = json.Marshal(result{"type": "e2ee_ready", "protected": result{"v": 1, "message": base64.StdEncoding.EncodeToString(reply)}})
	if err != nil {
		return err
	}
	s.SetWriteDeadline(time.Now().Add(3 * time.Second))
	return s.Conn.WriteMessage(websocket.TextMessage, s.ready)
}

const chunkSize = 65535 - 16 - 6

func (s *sessionSocket) writeRecord(kind byte, data []byte) error {
	var record []byte
	total := len(data)
	for {
		n := min(chunkSize, len(data))
		header := []byte{kind, 0}
		if len(data) == total {
			header[1] |= 1
		}
		if n == len(data) {
			header[1] |= 2
		}
		plain := append(binary.BigEndian.AppendUint32(header, uint32(total)), data[:n]...)
		var err error
		record, err = s.send.Encrypt(binary.BigEndian.AppendUint16(record, uint16(n+22)), nil, plain)
		if err != nil {
			return err
		}
		data = data[n:]
		if len(data) == 0 {
			break
		}
	}
	if s.binary {
		return s.Conn.WriteMessage(websocket.BinaryMessage, record)
	}
	return s.Conn.WriteMessage(websocket.TextMessage, []byte(base64.StdEncoding.EncodeToString(record)))
}

func (s *sessionSocket) readRecord() (int, []byte, error) {
	for {
		kind, b, err := s.Conn.ReadMessage()
		if err != nil {
			return 0, nil, err
		}
		if kind == websocket.TextMessage {
			if s.hello != nil && bytes.Equal(b, s.hello) {
				if err := s.Conn.WriteMessage(websocket.TextMessage, s.ready); err != nil {
					return 0, nil, err
				}
				continue
			}
			b, err = base64.StdEncoding.Strict().DecodeString(string(b))
			if err != nil {
				return 0, nil, badRecord
			}
		}
		s.hello, s.ready = nil, nil
		var data []byte
		var frameKind byte
		var total int
		for len(b) > 0 {
			if len(b) < 2 {
				return 0, nil, badRecord
			}
			n := int(binary.BigEndian.Uint16(b))
			b = b[2:]
			if n > len(b) || n < 22 {
				return 0, nil, badRecord
			}
			plain, err := s.receive.Decrypt(nil, nil, b[:n])
			if err != nil {
				return 0, nil, badRecord
			}
			b = b[n:]
			want := byte(0)
			if len(data) == 0 {
				frameKind = plain[0]
				total = int(binary.BigEndian.Uint32(plain[2:]))
				want = 1
			}
			if len(b) == 0 {
				want |= 2
			}
			if frameKind > 1 || frameKind != plain[0] || plain[1] != want || int(binary.BigEndian.Uint32(plain[2:])) != total || len(plain)-6 != min(total-len(data), chunkSize) {
				return 0, nil, badRecord
			}
			data = append(data, plain[6:]...)
			if len(data) == total {
				if len(b) != 0 {
					return 0, nil, badRecord
				}
				return int(frameKind) + 1, data, nil
			}
		}
		return 0, nil, badRecord
	}
}

func (s *sessionSocket) ReadMessage() (int, []byte, error) {
	if s.receive == nil {
		return s.Conn.ReadMessage()
	}
	return s.readRecord()
}
