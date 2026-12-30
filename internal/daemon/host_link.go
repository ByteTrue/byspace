package daemon

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"github.com/flynn/noise"
	"github.com/gorilla/websocket"
	"net/url"
	"time"
)

// One protected request per connection. There are no routed frames or
// nested sessions. Link keys cannot sign the normal device transcript.
func hostProof(origin, server, pin, nonce string) string {
	return "byspace-host/1\x00" + origin + "\x00" + server + "\x00" + pin + "\x00" + nonce
}

func (h host) connect(ctx context.Context, origin string) (*sessionSocket, string) {
	q := url.Values{"hostLink": {"1"}}
	if h.transport == "relay" {
		q = url.Values{"role": {"client"}, "v": {"2"}, "serverId": {h.server}}
	}
	u := url.URL{Scheme: "ws", Host: h.addr, Path: "/ws", RawQuery: q.Encode()}
	d := websocket.Dialer{HandshakeTimeout: 4 * time.Second}
	c, _, e := d.DialContext(ctx, u.String(), nil)
	if e != nil {
		return nil, "offline"
	}
	ws := &sessionSocket{Conn: c}
	ok := false
	defer func() {
		if !ok {
			ws.Close()
		}
	}()
	deadline := time.Now().Add(8 * time.Second)
	ws.SetReadDeadline(deadline)
	ws.SetWriteDeadline(deadline)
	ws.SetReadLimit(64 << 10)
	hs, e := noise.NewHandshakeState(noise.Config{
		CipherSuite: noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256),
		Pattern:     noise.HandshakeNK, Prologue: []byte("paseo-relay-e2ee/1"), Initiator: true, PeerStatic: canonical(h.pin, 32)})
	if e != nil {
		return nil, "invalid_identity"
	}
	first, _, _, e := hs.WriteMessage(nil, []byte{1, 1})
	enc := base64.StdEncoding
	if e != nil || len(first) < 32 || ws.WriteJSON(result{"type": "e2ee_hello", "key": enc.EncodeToString(first[:32]), "capabilities": result{"binaryCiphertext": true}, "protected": result{"v": 1, "message": enc.EncodeToString(first)}}) != nil {
		return nil, "offline"
	}
	var ready struct {
		Type      string
		Protected struct {
			V       int
			Message string
		}
	}
	if c.ReadJSON(&ready) != nil || ready.Type != "e2ee_ready" || ready.Protected.V != 1 {
		return nil, "identity_unverified"
	}
	reply, e := enc.Strict().DecodeString(ready.Protected.Message)
	if e != nil {
		return nil, "identity_unverified"
	}
	params, send, receive, e := hs.ReadMessage(nil, reply)
	if e != nil || string(params) != "\x01\x01" {
		return nil, "identity_unverified"
	}
	ws.binary, ws.send, ws.receive = true, send, receive
	signer := h.signer()
	key := h.linkPublicKey()
	if ws.WriteJSON(result{"type": "hello", "clientType": "cli", "clientId": h.id, "protocolVersion": 1, "hostOrigin": origin, "capabilities": result{"device_auth": true}, "device": result{"alg": "ed25519", "publicKeyB64": key}}) != nil {
		return nil, "offline"
	}
	var ch struct{ Type, ServerID, DaemonPublicKeyB64, Nonce string }
	if !readHelloFrame(ws, &ch) || ch.Type != "hello.challenge" || ch.ServerID != h.server || ch.DaemonPublicKeyB64 != h.pin || canonical(ch.Nonce, 32) == nil {
		return nil, "server_id_mismatch"
	}
	sig := ed25519.Sign(signer, []byte(hostProof(origin, h.server, h.pin, ch.Nonce)))
	if ws.WriteJSON(result{"type": "hello.proof", "alg": "ed25519", "signatureB64": enc.EncodeToString(sig)}) != nil {
		return nil, "offline"
	}
	ok = true
	return ws, ""
}
