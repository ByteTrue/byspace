package daemon

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
)

type credential struct {
	ID           string     `json:"id"`
	AccountID    string     `json:"accountId"`
	Alg          string     `json:"alg"`
	PublicKeyB64 string     `json:"publicKeyB64"`
	Label        string     `json:"label"`
	ClientType   string     `json:"clientType"`
	CreatedAt    time.Time  `json:"createdAt"`
	LastUsedAt   time.Time  `json:"lastUsedAt"`
	RevokedAt    *time.Time `json:"revokedAt"`
}

func (d accessData) devices(id string) []credential {
	list := []credential{}
	for _, c := range d.Credentials {
		if c.AccountID == id {
			list = append(list, c)
		}
	}
	return list
}

func (a *access) identity() error {
	id, err := os.ReadFile(filepath.Join(a.home, "server-id"))
	if err != nil {
		return err
	}
	a.serverID = strings.TrimSpace(string(id))
	name := filepath.Join(a.home, "daemon-key")
	info, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		key, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(key.Bytes())
		if ce := f.Close(); err != nil {
			return err
		} else if ce != nil {
			return ce
		}
	} else if err != nil || !info.Mode().IsRegular() {
		return errors.New("invalid daemon identity")
	}
	b, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	key, err := ecdh.X25519().NewPrivateKey(b)
	if err != nil {
		return errors.New("invalid daemon key")
	}
	a.relay.key = key.Bytes()
	a.publicKey = base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	a.peers = make(map[*peer]bool)
	return nil
}

type hello struct {
	HostOrigin                 string
	ClientInfo                 clientInfo
	AppVersion                 string
	Type, ClientType, ClientID string
	ProtocolVersion            int
	Device                     *struct{ Alg, PublicKeyB64, Label string }
	Invite                     *string
	Auth                       *struct{ Kind, Password string }
	SessionPermissions         []string
	Capabilities               map[string]json.RawMessage
}

func (h hello) has(capability string) bool { return string(h.Capabilities[capability]) == "true" }

func canonical(raw string, n int) []byte {
	b, err := base64.StdEncoding.Strict().DecodeString(raw)
	if err != nil || len(b) != n || base64.StdEncoding.EncodeToString(b) != raw {
		return nil
	}
	return b
}

func readHelloFrame(ws *sessionSocket, frame any) bool {
	kind, data, err := ws.ReadMessage()
	if os.IsTimeout(err) {
		ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "Hello timeout"), time.Now().Add(time.Second))
		return false
	}
	return err == nil && kind == websocket.TextMessage && utf8.Valid(data) && json.Unmarshal(data, frame) == nil
}

func (a *access) prove(ws *sessionSocket, h hello) bool {
	key := canonical(h.Device.PublicKeyB64, ed25519.PublicKeySize)
	if !h.has("device_auth") || key == nil || h.Device.Alg != "ed25519" || utf8.RuneCountInString(h.Device.Label) > 128 {
		return false
	}
	var challenge [32]byte
	rand.Read(challenge[:])
	nonce := base64.StdEncoding.EncodeToString(challenge[:])
	ws.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if err := ws.WriteJSON(result{"type": "hello.challenge", "serverId": a.serverID, "daemonPublicKeyB64": a.publicKey, "nonce": nonce}); err != nil {
		return false
	}
	var proof struct{ Type, Alg, SignatureB64 string }
	if !readHelloFrame(ws, &proof) || proof.Type != "hello.proof" || proof.Alg != "ed25519" {
		return false
	}
	// COMPAT(deviceAuth): the transcript prefix is a wire constant, not an application identifier.
	text := "paseo-device-auth/1\x00" + a.serverID + "\x00" + a.publicKey + "\x00" + nonce
	if h.HostOrigin != "" {
		text = hostProof(h.HostOrigin, a.serverID, a.publicKey, nonce)
	}
	return ed25519.Verify(key, []byte(text), canonical(proof.SignatureB64, ed25519.SignatureSize))
}

var closeReasons = map[string]string{
	"password_required": "Password required", "incorrect_password": "Incorrect password",
	"incompatible_protocol": "Incompatible protocol version",
	"auth_required":         "Authentication required", "invalid_credential": "Invalid credential",
	"invalid_invite": "Invalid invite", "invite_expired": "Invite expired", "invite_used": "Invite already used",
}

func reject(ws *sessionSocket, h hello, reason string) {
	ws.SetWriteDeadline(time.Now().Add(2 * time.Second))
	code := 4401
	accepts := []string{"device_auth", "invite"}
	if reason == "unavailable" {
		ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(1013, "Access store unavailable"))
		return
	}
	if reason == "throttled" {
		ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(1013, "Too many password attempts"))
		return
	}
	if reason != "password_required" && reason != "incorrect_password" && !h.has("evolvable_hello_rejection") {
		reason = "incompatible_protocol"
	}
	switch reason {
	case "password_required", "incorrect_password":
		accepts = []string{"password"}
	case "incompatible_protocol":
		code = 4003
		accepts = []string{}
	case "invalid_invite", "invite_expired", "invite_used":
		accepts = []string{"invite"}
	}
	if h.has("evolvable_hello_rejection") || h.has("hello_rejection") || h.Auth != nil {
		ws.WriteJSON(result{"type": "hello.rejected", "reason": reason, "accepts": accepts})
	}
	ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(code, closeReasons[reason]))
}

func (a *access) connect(w http.ResponseWriter, r *http.Request) {
	a.upgrade(w, r, false)
}

func (a *access) upgrade(w http.ResponseWriter, r *http.Request, private bool) {
	if !websocket.IsWebSocketUpgrade(r) {
		http.Error(w, "Authentication required", 401)
		return
	}
	// protected validates both Host and Origin before upgrade.
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	upgrade, protocol := handshakePassword(r)
	if protocol != "" {
		up.Subprotocols = []string{protocol}
	}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	socket := &sessionSocket{Conn: ws}
	if !private && r.URL.Query().Get("hostLink") == "1" && socket.handshake(a.relay.key, a.publicKey) != nil {
		return
	}
	a.authenticate(socket, upgrade, private)
}

func (a *access) authenticate(ws *sessionSocket, upgrade string, private bool) {
	ws.SetReadLimit(64 << 10)
	ws.SetReadDeadline(time.Now().Add(15 * time.Second))
	var h hello
	if !readHelloFrame(ws, &h) || h.Type != "hello" {
		return
	}
	for _, permission := range h.SessionPermissions {
		if !slices.Contains(supported, permission) {
			reject(ws, h, "incompatible_protocol")
			return
		}
	}
	if h.ProtocolVersion != 1 || h.ClientID == "" || h.Invite != nil && (*h.Invite == "" || len(*h.Invite) > 256) || !slices.Contains([]string{"browser", "mobile", "cli", "mcp"}, h.ClientType) {
		reject(ws, h, "incompatible_protocol")
		return
	}
	if private {
		h.Device = nil
	}
	if h.Auth != nil && h.Auth.Kind != "password" || h.Device != nil && !a.prove(ws, h) {
		reject(ws, h, "invalid_credential")
		return
	}
	if h.HostOrigin != "" {
		if ws.receive != nil && h.Device != nil && relayID.MatchString(h.HostOrigin) {
			a.serveHost(ws, h)
		}
		return
	}
	var codecs []string
	json.Unmarshal(h.Capabilities["frame_codecs"], &codecs)
	ws.codec = slices.Contains(codecs, "deflate-raw")
	ws.chunks = h.has("binary_chunking_v1")
	ws.replay = h.has("terminal_chunked_replay")
	p, reason := a.admit(ws, h, upgrade, private)
	if reason != "" {
		reject(ws, h, reason)
		return
	}
	a.serve(p)
}

func (a *access) admit(ws *sessionSocket, h hello, upgrade string, private bool) (*peer, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if ws.link != nil && (private || ws.link != a.relay.link) {
		return nil, "auth_required"
	}
	var cred credential
	var reason string
	if private {
		cred.AccountID = "owner"
	} else if h.Invite != nil {
		cred, reason = a.redeem(h)
	} else if cred, reason = a.stored(h); cred.ID == "" && reason == "" {
		cred, reason = a.withPassword(sourceIP(ws.RemoteAddr().String()), upgrade, h)
	}
	if reason != "" {
		return nil, reason
	}
	if a.data.account(cred.AccountID) == nil {
		return nil, "auth_required"
	}
	p := &peer{boundedTimeline: h.has("bounded_timeline_pages"), rewindOps: h.has("timeline_rewind_operations"),
		private: private, clientID: h.ClientID, id: "session_" + rand.Text(), connected: time.Now().UTC(),
		info: h.ClientInfo, version: h.AppVersion, clientType: h.ClientType,
		ceiling: h.SessionPermissions, account: cred.AccountID, credential: cred.ID,
		events: map[string][]string{}, subscriptions: map[string]string{},
		ws: ws, queue: make(chan outbound, 32),
	}
	if h.Device != nil && cred.ID == "" {
		proof := newCredential(cred.AccountID, h)
		p.proven = &proof
	}
	a.peers[p] = true
	p.lastInfo = a.serverInfo(p)
	p.emit("status", p.lastInfo)
	a.clientsChanged()
	return p, ""
}

func (a *access) redeem(h hello) (credential, string) {
	if h.Device == nil {
		return credential{}, "invalid_invite"
	}
	hash := digest(*h.Invite)
	next := a.data
	now := time.Now().UTC()
	for k, i := range next.Invitations {
		if i.Digest != hash {
			continue
		}
		if i.Spent {
			return credential{}, "invite_used"
		}
		if !now.Before(i.ExpiresAt) {
			return credential{}, "invite_expired"
		}
		id := i.AccountID
		if i.Kind == "new_account" {
			id = "acc_" + rand.Text()
			next.Accounts = append(next.Accounts, account{ID: id, Label: i.Label, Permissions: i.Permissions, CreatedAt: now})
		} else if next.account(id) == nil {
			return credential{}, "invalid_invite"
		}
		next.Invitations = slices.Clone(next.Invitations)
		next.Invitations[k].Spent = true
		c := newCredential(id, h)
		next.Credentials = slices.DeleteFunc(slices.Clone(next.Credentials), func(old credential) bool { return old.PublicKeyB64 == c.PublicKeyB64 })
		next.Credentials = append(next.Credentials, c)
		if err := a.save(next); err != nil {
			return credential{}, "unavailable"
		}
		a.changed()
		return c, ""
	}
	return credential{}, "invalid_invite"
}

func newCredential(id string, h hello) credential {
	now := time.Now().UTC()
	label := strings.TrimSpace(h.Device.Label)
	if label == "" {
		label = h.ClientType
	}
	return credential{ID: "cred_" + rand.Text(), AccountID: id, Alg: "ed25519", PublicKeyB64: h.Device.PublicKeyB64, ClientType: h.ClientType, Label: label, CreatedAt: now, LastUsedAt: now}
}
