package daemon

import (
	"bytes"
	"compress/flate"
	"encoding/json"
	"io"
	"unicode/utf8"

	"github.com/gorilla/websocket"
)

// Session control messages retain the existing limit after reassembly and
// decompression. Bulk transfers have separate application-level contracts.
const sessionLimit = 768 << 10

// A one MiB edit can expand to 1.34 MiB in base64 or six MiB as
// escaped JSON. The larger allowance applies only to file writes.
const editFrameLimit = 6<<20 + 64<<10

func (s *sessionSocket) writeFrame(kind byte, b []byte) error {
	if s.link != nil {
		return s.writeRecord(kind, b)
	}
	return s.Conn.WriteMessage(int(kind)+1, b)
}
func (s *sessionSocket) WriteJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.writeFrame(0, b)
}

// The client selects its codec only after it has read server_info.
func (s *sessionSocket) writeSession(frame result) error {
	message, _ := frame["message"].(result)
	payload, _ := message["payload"].(result)
	if frame["type"] == "desktop.browser" || !s.codec || payload["status"] == "server_info" {
		return s.WriteJSON(frame)
	}
	b, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if len(b) >= 1024 {
		var buf bytes.Buffer
		buf.Write([]byte{0x31, 1, 0, 7})
		w, err := flate.NewWriter(&buf, flate.BestSpeed)
		if err != nil {
			return err
		}
		if _, err = w.Write(b); err != nil {
			return err
		}
		if err = w.Close(); err != nil {
			return err
		}
		if buf.Len() < len(b) {
			return s.writeFrame(1, buf.Bytes())
		}
	}
	return s.writeFrame(0, b)
}

// One reader per physical connection preserves dispatch order and prevents
// an incomplete or slow sequence from blocking other devices.
func (s *sessionSocket) readSession(v any, upload *[]byte) error {
	var data []byte
	var encoded bool
	for {
		kind, b, err := s.ReadMessage()
		if err != nil {
			return err
		}
		if kind == websocket.TextMessage {
			if data != nil {
				return badRecord
			}
			data = b
			break
		}
		if data == nil && len(b) >= 3 && len(b) <= 2*sessionLimit && b[0] >= 16 && b[0] <= 18 && b[1] != 0 && int(b[1])+2 <= len(b) {
			*upload = b
			return nil
		}
		if data == nil && len(b) >= 2 && len(b) <= sessionLimit && (b[0] == 2 || b[0] == 3) {
			s.terminalFrame = b
			return nil
		}
		if len(b) <= 4 || b[0] != 0x31 || b[1] != 1 || b[2] != 0 || b[3] > 7 {
			return badRecord
		}
		start, end, compressed := b[3]&1 != 0, b[3]&2 != 0, b[3]&4 != 0
		if start != (data == nil) || !start && encoded != compressed || compressed && !s.codec || (!compressed || !start || !end) && !s.chunks || len(data)+len(b)-4 > editFrameLimit {
			return badRecord
		}
		encoded = compressed
		data = append(data, b[4:]...)
		if end {
			break
		}
	}
	if encoded {
		r := flate.NewReader(bytes.NewReader(data))
		defer r.Close()
		var err error
		data, err = io.ReadAll(io.LimitReader(r, editFrameLimit+1))
		if err != nil {
			return badRecord
		}
	}
	if len(data) > sessionLimit {
		var edit struct {
			Type    string
			Message struct{ Type string }
		}
		if len(data) > editFrameLimit || json.Unmarshal(data, &edit) != nil || edit.Type != "session" || edit.Message.Type != "fs.file.write.request" {
			return badRecord
		}
	}
	if !utf8.Valid(data) || json.Unmarshal(data, v) != nil {
		return badRecord
	}
	return nil
}
