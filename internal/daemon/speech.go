package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

type speechRequest struct {
	Type, RequestID, DictationID, Audio, Format, AgentID, ModelID, ID string
	Seq, FinalSeq                                                     *int
	Enabled, IsLast                                                   bool
}
type dictation struct {
	id         string
	pcm        []byte
	pending    map[int][]byte
	size, next int
	cancel     context.CancelFunc
}

func (p *peer) stopSpeech() {
	if p.voice != nil {
		p.voice.abort()
		p.voice = nil
	}
	p.stopDictation()
}
func (p *peer) stopDictation() {
	if p.dict != nil && p.dict.cancel != nil {
		p.dict.cancel()
	}
	p.dict = nil
}
func (p *peer) dictError(id, msg string, retry bool) {
	p.emit("dictation_stream_error", result{"dictationId": id, "error": msg, "retryable": retry})
}
func (a *access) speechFrame(p *peer, raw []byte) bool {
	var r speechRequest
	if json.Unmarshal(raw, &r) != nil {
		return false
	}
	switch r.Type {
	case "set_voice_mode", "voice_audio_chunk", "audio_played", "abort_request":
		a.voiceFrame(p, r)
		return true
	}
	if strings.HasPrefix(r.Type, "speech.local_models.") {
		a.modelFrame(p, r)
		return true
	}
	if !strings.HasPrefix(r.Type, "dictation_stream_") {
		return false
	}
	id := r.DictationID
	if !a.caller(p).can("workspace.write") {
		p.dictError(id, "Permission denied", false)
		return true
	}
	if id == "" || len(id) > 256 {
		return true
	}
	d := p.dict
	if r.Type == "dictation_stream_start" {
		p.stopDictation()
		stt := a.audioSite("dictation", "stt")
		if m := localModel(stt, "stt"); m != nil && !m.installed(a.modelPath(m)) && object(object(a.clientSettings["features"])["dictation"])["enabled"] == true {
			p.emit("dictation_stream_error", result{"dictationId": id, "error": "Missing local speech model", "reasonCode": "models_missing", "missingModelIds": []string{m.ID}, "retryable": true})
			return true
		}
		if r.Format != speechPCM || object(object(a.clientSettings["features"])["dictation"])["enabled"] != true || !speechAvailable(stt, "stt") {
			p.dictError(id, "Dictation STT not configured", false)
			return true
		}
		p.dict = &dictation{id: id, pending: map[int][]byte{}}
		p.emit("dictation_stream_ack", result{"dictationId": id, "ackSeq": -1})
		return true
	}
	if d == nil || d.id != id {
		if r.Type != "dictation_stream_cancel" {
			p.dictError(id, "Dictation stream not started", true)
		}
		return true
	}
	switch r.Type {
	case "dictation_stream_cancel":
		p.stopDictation()
	case "dictation_stream_chunk":
		if d.cancel != nil {
			return true
		}
		if r.Format != speechPCM || r.Seq == nil || *r.Seq < 0 || *r.Seq > d.next+1024 {
			p.stopDictation()
			p.dictError(id, "Invalid dictation chunk", true)
			return true
		}
		seq := *r.Seq
		if seq >= d.next && d.pending[seq] == nil {
			b, e := base64.StdEncoding.DecodeString(r.Audio)
			if e != nil || len(b) == 0 || len(b)%2 != 0 || len(b)+d.size > audioLimit {
				p.stopDictation()
				p.dictError(id, "Invalid or oversized audio", false)
				return true
			}
			d.size += len(b)
			d.pending[seq] = b
			for d.pending[d.next] != nil {
				d.pcm = append(d.pcm, d.pending[d.next]...)
				delete(d.pending, d.next)
				d.next++
			}
		}
		p.emit("dictation_stream_ack", result{"dictationId": id, "ackSeq": d.next - 1})
	case "dictation_stream_finish":
		if d.cancel != nil {
			return true
		}
		if r.FinalSeq == nil || d.next == 0 || d.next-1 != *r.FinalSeq || len(d.pending) != 0 {
			p.stopDictation()
			p.dictError(id, "Incomplete dictation stream", true)
			return true
		}
		ctx, cancel := context.WithTimeout(a.sessions.ctx, 60*time.Second)
		d.cancel = cancel
		site := a.audioSite("dictation", "stt")
		p.emit("dictation_stream_finish_accepted", result{"dictationId": id, "timeoutMs": 65000})
		a.sessions.group.Add(1)
		go func() {
			defer a.sessions.group.Done()
			defer cancel()
			text, err := transcribe(ctx, site, d.pcm)
			a.mu.Lock()
			defer a.mu.Unlock()
			if p.dict != d || !a.peers[p] || !a.caller(p).can("workspace.write") {
				return
			}
			p.dict = nil
			if err != nil {
				p.dictError(id, err.Error(), true)
				return
			}
			p.emit("dictation_stream_final", result{"dictationId": id, "text": text})
		}()
	}
	return true
}
