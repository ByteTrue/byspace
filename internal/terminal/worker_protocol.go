package terminal

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/proc"
)

// The control handshake is independent of the data protocol. A successor
// must support the same singleton version and all four features.
const (
	WorkerRole   = "--internal-pty-worker"
	dataProtocol = "1-1:fence,resume,modes,tree"
	lease        = 15 * time.Second
	claimWindow  = 30 * time.Second
	maxControl   = 64 << 10
	maxRequest   = 4 << 20
	maxReply     = 128 << 20
)

var errFence = errors.New("terminal worker ownership could not be verified")

type election struct {
	PID            int
	Birth, Started string
}

func elected(l daemon.PIDLockInfo) election { return election{l.PID, l.ProcessIdentity, l.StartedAt} }
func (e election) current(dir, host string) bool {
	l, ok := daemon.ReadPIDLock(dir)
	return ok && e.Birth != "" && e.Started != "" && e == elected(l) && l.ServerID == host &&
		!daemon.IsStale(dir, l) && proc.CaptureProcessIdentity(e.PID) == e.Birth
}

type identity struct {
	Home, Principal, Host, ID, Workspace, Cwd, Nonce string
	PID                                              int
	Birth                                            string
}

type build struct{ Version, Digest, Protocol string }

func image(path, version string) (build, error) {
	f, err := os.Open(path)
	if err != nil {
		return build{}, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return build{}, err
	}
	return build{version, hex.EncodeToString(h.Sum(nil)), dataProtocol}, nil
}

type grant struct {
	Session         identity
	Origin, Target  build
	Previous        election
	Epoch           uint64
	Secret, Cleanup string
}

type bootstrap struct {
	grant
	Probe bool
}

type proof struct {
	Owner                    election
	Build                    build
	Epoch                    uint64
	Action, Challenge, Claim string
	MAC                      []byte
}

func (g grant) sign(p proof, challenge, side string) []byte {
	key := g.Secret
	if p.Action == "stop" || p.Action == "status" {
		key = g.Cleanup
	}
	p.MAC = nil
	h := hmac.New(sha256.New, []byte(key))
	_ = json.NewEncoder(h).Encode([]any{side, challenge, g.Session, g.Origin, g.Target, g.Previous, p})
	return h.Sum(nil)
}

func send(w io.Writer, value any, limit int) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) > limit {
		return errors.New("terminal worker frame too large")
	}
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(data)))
	if _, err = w.Write(n[:]); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

func receive(r io.Reader, value any, limit int) error {
	var n [4]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(n[:])
	if size == 0 || size > uint32(limit) {
		return errors.New("invalid terminal worker frame")
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(r, b); err != nil {
		return err
	}
	return json.Unmarshal(b, value)
}

func (g grant) authenticate(c net.Conn, p proof) error {
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if !workerPeer(c, g.Session.PID, false) || proc.CaptureProcessIdentity(g.Session.PID) != g.Session.Birth {
		return errFence
	}
	var challenge string
	if err := receive(c, &challenge, maxControl); err != nil {
		return err
	}
	p.Challenge = rand.Text()
	p.MAC = g.sign(p, challenge, "daemon")
	if err := send(c, p, maxControl); err != nil {
		return err
	}
	var reply []byte
	if err := receive(c, &reply, maxControl); err != nil {
		return err
	}
	if !hmac.Equal(reply, g.sign(p, challenge, "worker")) {
		return errFence
	}
	return send(c, p.Challenge, maxControl)
}

type request struct {
	Epoch, Seq uint64
	Op         string
	Bytes      []byte
	Rows, Cols uint16
	Colors     palette
	Revision   int64
	Slot       uint8
	Lines      int
	Strip      bool
	Secret     string
	Target     *build `json:",omitempty"`
}

type reply struct {
	Chunks                           [][]byte
	Changed                          bool
	Seq                              uint64
	Error                            string
	Event                            string
	Bytes                            []byte
	Revision                         int64
	Rows, Cols                       uint16
	Lines                            []string
	PID                              int
	Command, Activity, Reason, Token string
	Output                           time.Time
	Code                             *int
	URL                              string
}
