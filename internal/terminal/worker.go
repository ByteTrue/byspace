// Package terminal keeps one PTY per independent, owner-only worker. Only its
// private IPC endpoint survives a daemon replacement, never a client grant.
package terminal

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/local"
)

type Info struct {
	Activity    *Activity      `json:"activity,omitempty"`
	PeerPorts   map[string]int `json:"peerPorts,omitempty"`
	IsScript    bool           `json:"isScript,omitempty"`
	Port        int            `json:"port,omitempty"`
	ExitCode    *int           `json:"exitCode,omitempty"`
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Cwd         string         `json:"cwd"`
	WorkspaceID string         `json:"workspaceId"`
	CreatedAt   string         `json:"createdAt"`
	Title       string         `json:"title,omitempty"`
}
type Size struct {
	Rows   int    `json:"rows"`
	Cols   int    `json:"cols"`
	Intent string `json:"intent,omitempty"`
}

func (s Size) Valid() bool { return s.Rows > 0 && s.Cols > 0 && s.Rows <= 4096 && s.Cols <= 4096 }

type Launch struct {
	Env     []string
	Info    Info
	Command string
	Args    []string
	Size    Size
}
type Handle struct {
	WorkerPID int
	updates   *json.Decoder
	exited    chan struct{}
	done      *scriptResult
	Info      Info
	dir       string
	monitor   net.Conn
	parsed    bool
}

func (h *Handle) Wait() { h.WaitActivity(nil) }
func (h *Handle) WaitActivity(onChange func(*Activity)) {
	if h.done != nil {
		return
	}
	for {
		var activity *Activity
		if h.updates.Decode(&activity) != nil {
			break
		}
		if onChange != nil {
			onChange(activity)
		}
	}
	h.monitor.Close()
	close(h.exited)
}

func (h *Handle) connect(action string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c, err := local.Dial(ctx, h.dir)
	if err != nil {
		return nil, err
	}
	c.SetDeadline(time.Now().Add(time.Second))
	if err = json.NewEncoder(c).Encode(action); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (h *Handle) Kill() error {
	if h.done != nil {
		h.Forget()
		return nil
	}
	return h.control("kill")
}

// A delayed acknowledgement must not clear a newer program status.
func (h *Handle) Acknowledge() bool {
	current := h.Info.Activity
	if current == nil || current.Attention == "" || h.done != nil {
		return false
	}
	if h.control("acknowledge:"+strconv.FormatInt(current.Changed, 10)) != nil {
		return false
	}
	h.Info.Activity = &Activity{State: "idle", Changed: time.Now().UnixMilli()}
	return true
}

func (h *Handle) Rename(title string) error {
	if err := h.control("rename:" + title); err != nil {
		return err
	}
	h.Info.Title = title
	return nil
}

func (h *Handle) Stop() error {
	if h.done != nil {
		return nil
	}
	defer h.monitor.Close()
	if err := h.Kill(); err != nil {
		return err
	}
	h.monitor.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, err := io.Copy(io.Discard, h.monitor)
	return err
}

func (h *Handle) control(action string) error {
	c, err := h.connect(action)
	if err != nil {
		return err
	}
	defer c.Close()
	var ok bool
	if err = json.NewDecoder(c).Decode(&ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("terminal operation failed")
	}
	return nil
}

// The watch greeting is additive. Older workers drain in place. Unsupported
// workers are left alone, never signalled by pid or replaced at their path.
func watch(dir string) (*Handle, error) {
	h, e := liveWatch(dir)
	if e == nil {
		return h, nil
	}
	if h, err := completed(dir); err == nil {
		return h, nil
	}
	return nil, e
}
func liveWatch(dir string) (*Handle, error) {
	h := &Handle{dir: dir, exited: make(chan struct{})}
	c, err := h.connect("watch")
	if err != nil {
		return nil, err
	}
	var greeting struct {
		WorkerPID int
		Version   int
		Parsed    bool
		Info      Info
	}
	h.updates = json.NewDecoder(c)
	if h.updates.Decode(&greeting) != nil || greeting.Version != 1 {
		c.Close()
		return nil, errors.New("unsupported terminal worker")
	}
	c.SetDeadline(time.Time{})
	h.monitor = c
	h.Info = greeting.Info
	h.WorkerPID = greeting.WorkerPID
	h.parsed = greeting.Parsed
	return h, nil
}

func Discover(home string) []*Handle {
	base := filepath.Join(home, "terminals")
	entries, _ := os.ReadDir(base)
	var out []*Handle
	for _, e := range entries {
		if !e.IsDir() || len(e.Name()) != 26 {
			continue
		}
		if h, err := watch(filepath.Join(base, e.Name())); err == nil {
			out = append(out, h)
		}
	}
	return out
}

func Start(home string, l Launch) (*Handle, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	base := filepath.Join(home, "terminals")
	if err = local.Prepare(base); err != nil {
		return nil, err
	}
	dir := filepath.Join(base, rand.Text())
	if err = local.MkdirPrivate(dir); err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "__pty", dir)
	// A terminal starts a fresh interactive environment. Do not inherit
	// deployment variables, auth settings, socket paths or injected agents.
	cmd.Env = []string{"TERM=xterm-256color", "BYSPACE_TERMINAL_ID=" + l.Info.ID}
	for _, k := range []string{"HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "LC_CTYPE", "SHELL", "PATH", "TMPDIR", "TMP", "TEMP", "SYSTEMROOT", "COMSPEC", "PATHEXT", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "WINDIR", "HOMEDRIVE", "HOMEPATH", "PROGRAMFILES", "PROGRAMDATA"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	cmd.Env = append(cmd.Env, l.Env...)
	local.Detach(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		os.Remove(dir)
		return nil, err
	}
	defer func() { go cmd.Wait() }()
	defer out.Close()
	json.NewEncoder(in).Encode(l)
	in.Close()
	out.(*os.File).SetReadDeadline(time.Now().Add(20 * time.Second))
	var status string
	if err = json.NewDecoder(out).Decode(&status); err != nil {
		cmd.Process.Kill()
		return nil, err
	}
	if status != "" {
		return nil, errors.New(status)
	}
	return watch(dir)
}

type device interface {
	io.ReadWriteCloser
	resize(Size) error
	observerOutput([]byte) []byte
	wait() int
	kill() error
}

func Serve(dir string) error {
	if filepath.Base(filepath.Dir(dir)) != "terminals" || len(filepath.Base(dir)) != 26 {
		return errors.New("invalid worker directory")
	}
	defer os.Remove(dir)
	err := serve(dir)
	if err != nil {
		json.NewEncoder(os.Stdout).Encode(err.Error())
	}
	return err
}

func serve(dir string) error {
	var l Launch
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 1<<20)).Decode(&l); err != nil {
		return err
	}
	if l.Command == "" {
		l.Command = os.Getenv("SHELL")
		if runtime.GOOS == "windows" {
			l.Command = "cmd.exe"
		} else if !filepath.IsAbs(l.Command) {
			l.Command = "/bin/sh"
		}
	}
	if !l.Size.Valid() {
		return errors.New("invalid size")
	}
	ln, err := local.Listen(dir)
	if err != nil {
		return err
	}
	defer ln.Close()
	engine, err := newVT(l.Size, filepath.Join(filepath.Dir(dir), "vt-cache"))
	if err != nil {
		return err
	}
	defer engine.close()
	d, err := open(l)
	if err != nil {
		return err
	}
	defer d.Close()
	screen := screen{engine: engine, size: l.Size, clients: make(map[net.Conn]*observer), drained: make(chan struct{})}
	go screen.pump(d)
	var infoMu sync.Mutex
	go func() {
		code := d.wait()
		// Drain final PTY bytes before closing the last observer. A descendant
		// holding the slave or a blocked reader must not keep the worker alive.
		select {
		case <-screen.drained:
		case <-time.After(500 * time.Millisecond):
		}
		// A successful kill can finish the PTY before the control goroutine
		// writes its acknowledgement. Do not exit the worker mid-reply.
		infoMu.Lock()
		defer infoMu.Unlock()
		if l.Info.IsScript {
			screen.finish(dir, l.Info, code)
		}
		ln.Close()
	}()
	if err = json.NewEncoder(os.Stdout).Encode(""); err != nil {
		d.kill()
		return err
	}
	os.Stdout.Close()
	for {
		c, err := ln.Accept()
		if err != nil {
			return nil
		}
		go func() {
			defer c.Close()
			c.SetDeadline(time.Now().Add(3 * time.Second))
			var action string
			if json.NewDecoder(io.LimitReader(c, 4096)).Decode(&action) != nil {
				return
			}
			enc := json.NewEncoder(c)
			switch action {
			case "attach":
				screen.attach(c, d, -1, false)
			case "live":
				screen.attach(c, d, -2, false)
			case "plain":
				screen.attach(c, d, -1, true)
			case "watch":
				infoMu.Lock()
				info := l.Info
				infoMu.Unlock()
				screen.watch(c, info)
			case "kill":
				infoMu.Lock()
				enc.Encode(d.kill() == nil)
				infoMu.Unlock()
			default:
				if stamp, ok := strings.CutPrefix(action, "acknowledge:"); ok {
					screen.mu.Lock()
					activity := screen.activity.current
					matched := activity != nil && strconv.FormatInt(activity.Changed, 10) == stamp
					if matched {
						screen.activity.current = &Activity{State: "idle", Changed: time.Now().UnixMilli()}
					}
					screen.mu.Unlock()
					enc.Encode(matched)
					return
				}
				if n, ok := strings.CutPrefix(action, "attach:"); ok {
					if count, err := strconv.Atoi(n); err == nil && count >= 0 {
						screen.attach(c, d, count, false)
					}
					return
				}
				if title, ok := strings.CutPrefix(action, "rename:"); ok {
					infoMu.Lock()
					l.Info.Title = title
					infoMu.Unlock()
					enc.Encode(true)
				}
			}
		}()
	}
}
