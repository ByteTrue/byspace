package terminal

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Snapshot and registration share one lock. A subscriber sees each byte
// either in its snapshot or in the subsequent live stream, never both.
type observer struct {
	bytes atomic.Int64
	queue chan []byte
}
type screen struct {
	activity activityTracker
	mu       sync.Mutex
	size     Size
	engine   *vt
	owner    net.Conn
	clients  map[net.Conn]*observer
	drained  chan struct{}
	writers  sync.WaitGroup
	exiting  bool
}
type Input struct {
	Type string
	Data string
	Size
}
type Snapshot struct {
	Size
	Bytes              []byte
	History, TotalRows int
}

func (h *Handle) Attach(limit int, plain bool) (net.Conn, Snapshot, error) {
	if h.done != nil {
		return h.done.attach(limit, plain)
	}
	action := "attach"
	if h.parsed {
		switch {
		case plain:
			action = "plain"
		case limit == -2:
			action = "live"
		case limit >= 0:
			action = "attach:" + strconv.Itoa(limit)
		}
	}
	c, err := h.connect(action)
	if err != nil {
		return nil, Snapshot{}, err
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	var snapshot Snapshot
	dec := json.NewDecoder(io.LimitReader(c, 48<<20))
	if err = dec.Decode(&snapshot); err != nil {
		c.Close()
		return nil, Snapshot{}, err
	}
	c.SetDeadline(time.Time{})
	// Preserve any live output read ahead of the snapshot delimiter.
	pending := io.MultiReader(dec.Buffered(), c)
	if _, err = io.ReadFull(pending, make([]byte, 1)); err != nil {
		c.Close()
		return nil, Snapshot{}, err
	}
	return &stream{c, pending}, snapshot, nil
}

type stream struct {
	net.Conn
	reader io.Reader
}

func (s *stream) Read(b []byte) (int, error) { return s.reader.Read(b) }

func (s *screen) pump(d device) {
	defer func() {
		s.mu.Lock()
		s.exiting = true
		for _, o := range s.clients {
			close(o.queue)
		}
		s.mu.Unlock()
		s.writers.Wait()
		close(s.drained)
	}()
	buf := make([]byte, 32<<10)
	for {
		n, err := d.Read(buf)
		if n > 0 {
			b := bytes.Clone(buf[:n])
			s.mu.Lock()
			s.engine.feed(b, s.size)
			s.activity.feed(b)
			passive := d.observerOutput(b)
			for c, o := range s.clients {
				output := passive
				if c == s.owner {
					output = b
				}
				if o.bytes.Add(int64(len(output))) <= 4<<20 {
					select {
					case o.queue <- output:
						continue
					default:
					}
				}
				delete(s.clients, c)
				c.Close()
			}
			s.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (s *screen) attach(c net.Conn, d device, limit int, plain bool) {
	o := &observer{queue: make(chan []byte, 2048)}
	s.mu.Lock()
	if s.exiting {
		s.mu.Unlock()
		return
	}
	s.writers.Add(1)
	defer s.writers.Done()
	var snapshot Snapshot
	if limit != -2 {
		var err error
		snapshot, err = s.engine.snapshot(limit, plain)
		if err != nil {
			s.mu.Unlock()
			return
		}
	}
	snapshot.Size = s.size
	s.clients[c] = o
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.clients, c)
		if s.owner == c {
			s.owner = nil
		}
		s.mu.Unlock()
	}()
	if json.NewEncoder(c).Encode(snapshot) != nil {
		return
	}
	c.SetDeadline(time.Time{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		dec := json.NewDecoder(c)
		for {
			var i Input
			if dec.Decode(&i) != nil {
				return
			}
			switch i.Type {
			case "input":
				if _, err := io.WriteString(d, i.Data); err != nil {
					return
				}
			case "resize":
				s.mu.Lock()
				if i.Valid() && (i.Intent == "claim" || i.Intent == "" || s.owner == c && i.Intent == "update") {
					if d.resize(i.Size) == nil {
						s.owner = c
						s.engine.resize(i.Size)
						s.size = i.Size
					}
				}
				s.mu.Unlock()
			}
		}
	}()
	for {
		select {
		case <-done:
			return
		case b, ok := <-o.queue:
			if !ok {
				return
			}
			// Coalesce queued small writes without delaying an isolated keystroke.
			if len(o.queue) > 0 {
				batch := make([]byte, 0, 96<<10)
				batch = append(batch, b...)
				for len(o.queue) > 0 && len(batch) < 64<<10 {
					batch = append(batch, (<-o.queue)...)
				}
				b = batch
			}
			o.bytes.Add(-int64(len(b)))
			c.SetWriteDeadline(time.Now().Add(3 * time.Second))
			if _, err := c.Write(b); err != nil {
				return
			}
		}
	}
}
