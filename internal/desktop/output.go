package desktop

import (
	"encoding/json"
	"log/slog"
	"runtime"
)

func (w *Window) output(command string, args json.RawMessage) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return
	}
	h := w.host
	h.outputMu.Lock()
	defer h.outputMu.Unlock()
	if w.outputClosed || h.shuttingDown {
		return
	}
	if command == "setBadgeCount" {
		if h.SetBadge == nil {
			return
		}
		var data struct{ Count int64 }
		if json.Unmarshal(args, &data) != nil || data.Count < 0 || data.Count > 1<<53-1 {
			data.Count = 0
		}
		if err := h.SetBadge(data.Count); err != nil {
			slog.Warn("Cannot set desktop badge", "error", err)
		}
		return
	}
	var data struct{ Muted *bool }
	if json.Unmarshal(args, &data) != nil || data.Muted == nil || h.MuteIfUnmuted == nil {
		return
	}
	if !*data.Muted {
		h.releaseOutput(w)
		return
	}
	if len(h.muting) == 0 {
		restore, err := h.MuteIfUnmuted()
		if err != nil {
			slog.Warn("Cannot mute desktop output", "error", err)
			return
		}
		h.restore = restore
		h.muting = make(map[*Window]bool)
	}
	h.muting[w] = true
}

// Release only the output change we made. An already-muted device never
// supplies a restore function, even when several windows share the lease.
func (h *Host) releaseOutput(w *Window) {
	delete(h.muting, w)
	if len(h.muting) == 0 && h.restore != nil {
		restore := h.restore
		h.restore = nil
		if err := restore(); err != nil {
			slog.Warn("Cannot restore desktop output", "error", err)
		}
	}
}

func (w *Window) endOutput(closed bool) {
	h := w.host
	h.outputMu.Lock()
	defer h.outputMu.Unlock()
	w.outputClosed = w.outputClosed || closed
	h.releaseOutput(w)
}

func (h *Host) stopOutput() {
	h.outputMu.Lock()
	defer h.outputMu.Unlock()
	h.shuttingDown = true
	clear(h.muting)
	h.releaseOutput(nil)
	if h.closeOutput != nil {
		h.closeOutput()
		h.closeOutput = nil
	}
}
