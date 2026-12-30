package terminal

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"time"
)

// A completed script needs a replayable screen, not a resident PTY worker.
// The worker publishes it atomically before closing its watch connections.
type scriptResult struct {
	Info          Info
	Plain, Replay Snapshot
}

func (s *screen) finish(dir string, info Info, code int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	info.ExitCode = &code
	plain, err := s.engine.snapshot(2000, true)
	if err != nil {
		return err
	}
	replay, err := s.engine.snapshot(2000, false)
	if err != nil {
		return err
	}
	plain.Size, replay.Size = s.size, s.size
	data, err := json.Marshal(scriptResult{info, plain, replay})
	if err != nil {
		return err
	}
	temp := filepath.Join(dir, "result.tmp")
	if err = os.WriteFile(temp, data, 0600); err != nil {
		return err
	}
	return os.Rename(temp, filepath.Join(dir, "result"))
}
func completed(dir string) (*Handle, error) {
	b, e := os.ReadFile(filepath.Join(dir, "result"))
	if e != nil {
		return nil, e
	}
	var r scriptResult
	if json.Unmarshal(b, &r) != nil || !r.Info.IsScript || r.Info.ExitCode == nil {
		return nil, os.ErrInvalid
	}
	return &Handle{Info: r.Info, dir: dir, done: &r}, nil
}
func (h *Handle) Completed() (*Handle, error) { return completed(h.dir) }
func (h *Handle) Forget() {
	if h.done != nil {
		os.Remove(filepath.Join(h.dir, "result"))
		os.Remove(h.dir)
	}
}
func (r *scriptResult) attach(limit int, plain bool) (net.Conn, Snapshot, error) {
	c, other := net.Pipe()
	other.Close()
	if limit == -2 {
		return c, Snapshot{}, nil
	}
	if plain {
		return c, r.Plain, nil
	}
	return c, r.Replay, nil
}

func (h *Handle) WaitForExit() error {
	if h.done != nil {
		return nil
	}
	select {
	case <-h.exited:
		return nil
	case <-time.After(3 * time.Second):
		return os.ErrDeadlineExceeded
	}
}
