package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Voice ownership never transfers to a different socket, even for an
// identical account, agent and client ID. Each utterance supersedes the last.
type voiceSession struct {
	a               *access
	p               *peer
	agent, provider string
	pcm             []byte
	quiet           int
	turn            *voiceTurn
}
type voiceTurn struct {
	session  *voiceSession
	ctx      context.Context
	cancel   context.CancelFunc
	run      *agentRun
	playing  string
	speaking bool
}

func (t *voiceTurn) active() bool {
	v := t.session
	return t.ctx.Err() == nil && v.p.voice == v && v.turn == t && v.a.peers[v.p] && v.a.caller(v.p).can("workspace.write")
}
func (v *voiceSession) abort() {
	v.pcm = nil
	v.quiet = 0
	if t := v.turn; t != nil {
		t.cancel()
		v.turn = nil
		if r := t.run; r != nil && v.a.sessions.running[v.agent] == r && !r.disposed {
			if r.agent["activeTurn"] != nil {
				r.controlTurn("", func(string) {})
			} else {
				r.cancel()
			}
		}
	}
}
func (v *voiceSession) input(speaking bool) {
	v.p.emit("voice_input_state", result{"isSpeaking": speaking})
}
func (a *access) voiceFrame(p *peer, r speechRequest) {
	if r.Type != "set_voice_mode" {
		v := p.voice
		if v == nil || !a.caller(p).can("workspace.write") {
			return
		}
		switch r.Type {
		case "abort_request":
			if len(v.pcm) > 0 {
				v.input(false)
			}
			v.abort()
		case "voice_audio_chunk":
			v.capture(r)
		case "audio_played":
			if v.turn != nil && v.turn.playing == r.ID {
				v.turn.playing = ""
			}
		}
		return
	}
	if p.voice != nil {
		p.voice.abort()
		p.voice = nil
	}
	out := result{"requestId": r.RequestID, "agentId": nil, "enabled": false, "accepted": false, "error": nil}
	defer p.emit("set_voice_mode_response", out)
	if !a.caller(p).can("workspace.write") {
		out["error"] = "Permission denied"
		return
	}
	if !r.Enabled {
		out["accepted"] = true
		return
	}
	site := object(object(a.clientSettings["features"])["voiceMode"])
	if site["enabled"] != true {
		out["error"] = "Voice mode disabled"
		out["reasonCode"] = "disabled"
		return
	}
	if object(site["tts"])["provider"] == "local" && !ttsReady() {
		out["error"], out["reasonCode"], out["retryable"] = localTTSUnavailable, "tts_unavailable", false
		return
	}
	for _, kind := range []string{"stt", "tts"} {
		s := a.audioSite("voiceMode", kind)
		if m := localModel(s, kind); m != nil && !m.installed(a.modelPath(m)) {
			out["error"] = "Missing local speech model"
			out["reasonCode"] = "models_missing"
			out["missingModelIds"] = []string{m.ID}
			out["retryable"] = true
			return
		}
		if !speechAvailable(s, kind) {
			out["error"] = "Voice " + kind + " unavailable"
			out["reasonCode"] = kind + "_unavailable"
			return
		}
	}
	agent, e := a.loadAgent(r.AgentID)
	if e != nil || agent["archivedAt"] != nil || !a.activeWorkspace(agent) || !a.caller(p).can("workspace.read") {
		out["error"] = "Agent unavailable"
		return
	}
	if a.sessionToolProvider(str(agent["provider"])) == "" {
		out["error"] = "Provider does not support the speak tool"
		return
	}
	for other := range a.peers {
		if other.voice != nil && other.voice.agent == r.AgentID {
			out["error"] = "Voice session already active"
			return
		}
	}
	p.voice = &voiceSession{a: a, p: p, agent: r.AgentID, provider: str(agent["provider"])}
	out["accepted"], out["enabled"], out["agentId"] = true, true, r.AgentID
}

func (v *voiceSession) capture(r speechRequest) {
	b, e := base64.StdEncoding.DecodeString(r.Audio)
	if e != nil || r.Format != speechPCM || len(b)%2 != 0 || len(b) > 1<<20 {
		v.abort()
		v.input(false)
		return
	}
	// The Expo stream sends continuous mono PCM without an end marker. End
	// the utterance after 650 ms of silence, or at an explicit client stop.
	var energy int64
	for i := 0; i < len(b); i += 2 {
		sample := int64(int16(binary.LittleEndian.Uint16(b[i:])))
		energy += sample * sample
	}
	if energy > int64(len(b)/2)*450*450 {
		if len(v.pcm) == 0 {
			v.abort()
			v.input(true)
		}
		v.quiet = 0
	} else if len(v.pcm) == 0 {
		return
	} else {
		v.quiet += len(b)
	}
	v.pcm = append(v.pcm, b...)
	if !r.IsLast && v.quiet < 20800 && len(v.pcm) < 32000*90 {
		return
	}
	v.input(false)
	pcm := v.pcm
	v.pcm = nil
	ctx, cancel := context.WithTimeout(v.a.sessions.ctx, 5*time.Minute)
	t := &voiceTurn{session: v, ctx: ctx, cancel: cancel}
	v.turn = t
	site := v.a.audioSite("voiceMode", "stt")
	v.a.sessions.group.Add(1)
	go func() {
		defer v.a.sessions.group.Done()
		stt, stop := context.WithTimeout(ctx, 60*time.Second)
		defer stop()
		text, err := transcribe(stt, site, pcm)
		v.a.mu.Lock()
		defer v.a.mu.Unlock()
		if !t.active() {
			return
		}
		if err != nil || text == "" {
			v.p.emit("transcription_result", result{"requestId": newAgentID(), "text": ""})
			return
		}
		v.p.emit("transcription_result", result{"requestId": newAgentID(), "text": text})
		t.submit(text)
	}()
}

func (t *voiceTurn) submit(text string) {
	v := t.session
	a := v.a
	agent, e := a.loadAgent(v.agent)
	if e != nil || agent["provider"] != v.provider || agent["archivedAt"] != nil || !a.activeWorkspace(agent) || a.rewindPending(v.agent) || agent["status"] == "running" || a.sessions.running[v.agent] != nil {
		return
	}
	run := &agentRun{a: a, voice: t, agent: agent, owner: a.caller(v.p), text: text, authorized: t.active}
	t.run = run
	if run.prompt() != nil {
		return
	}
	a.runAgent(run, false, func(err error) {
		if err != nil && !run.disposed && run.agent["status"] != "error" {
			run.fail("Voice turn stopped")
		}
	})
}

func (t *voiceTurn) speak(m codexMessage, text string) bool {
	v := t.session
	if !t.active() || t.speaking || len(text) > 16000 {
		return t.run.toolReply(m, nil, "Voice output unavailable")
	}
	t.speaking = true
	site := v.a.audioSite("voiceMode", "tts")
	v.a.sessions.group.Add(1)
	go func() {
		defer v.a.sessions.group.Done()
		ctx, cancel := context.WithTimeout(t.ctx, 60*time.Second)
		defer cancel()
		var audio []byte
		var e error
		format := "pcm"
		if site["provider"] == "local" {
			format = "wav"
			audio, e = nativeSpeech(ctx, v.a.home, site, text)
		} else {
			audio, e = synthesize(ctx, site, text)
		}
		v.a.mu.Lock()
		defer v.a.mu.Unlock()
		t.speaking = false
		if !t.active() || t.run.disposed || v.a.sessions.running[v.agent] != t.run {
			return
		}
		if e != nil {
			message := "Speech synthesis failed"
			if e == errSpeechRuntime || e == errSpeechModel {
				message = e.Error()
			}
			t.run.toolReply(m, nil, message)
			return
		}
		group := newAgentID()
		t.playing = group + ":0"
		v.p.emit("audio_output", result{
			"id": t.playing, "groupId": group, "chunkIndex": 0, "isLastChunk": true,
			"audio": base64.StdEncoding.EncodeToString(audio), "format": format, "isVoiceMode": true,
		})
		t.run.toolReply(m, result{"success": true}, "")
	}()
	return true
}
func synthesize(ctx context.Context, s result, text string) ([]byte, error) {
	if s["provider"] != "openai" {
		return nil, errors.New(localTTSUnavailable)
	}
	model, voice := str(s["model"]), str(s["voice"])
	if model == "" {
		model = "tts-1"
	}
	if voice == "" {
		voice = "alloy"
	}
	b, _ := json.Marshal(result{"model": model, "voice": voice, "input": strings.TrimSpace(text), "response_format": "pcm"})
	pcm, err := postSpeech(ctx, s, "tts", "application/json", bytes.NewReader(b), audioLimit)
	if err != nil || len(pcm)%2 != 0 {
		return nil, errors.New("Invalid speech audio")
	}
	return pcm, nil
}
