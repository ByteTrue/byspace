package main_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSpeechPreferences(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	read := func() record {
		return rpc(t, c, record{"type": "get_daemon_config_request"}, "get_daemon_config_response")["config"].(record)
	}
	features, ok := read()["features"].(record)
	if !ok || features["dictation"].(record)["enabled"] != true || features["voiceMode"].(record)["enabled"] != false {
		t.Fatal(features)
	}
	set := func(stt record) record {
		v := rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"features": record{"dictation": record{"stt": stt}}}}, "set_daemon_config_response")
		raw, _ := json.Marshal(v)
		if strings.Contains(string(raw), "test-placeholder") {
			t.Fatal("credential in response")
		}
		return v["config"].(record)["features"].(record)["dictation"].(record)["stt"].(record)
	}
	if s := set(record{"provider": "openai", "baseUrl": "http://127.0.0.1:8011/v1", "apiKey": "test-placeholder", "language": "zh"}); s["hasApiKey"] != true {
		t.Fatal(s)
	}
	if s := set(record{"baseUrl": "http://127.0.0.1:8012/v1"}); s["hasApiKey"] != false || s["language"] != "zh" {
		t.Fatal(s)
	}
	if s := set(record{"provider": "local"}); s["baseUrl"] != nil || s["hasApiKey"] != nil {
		t.Fatal(s)
	}
	f.ok("onboard", "--no-relay")
	if read()["features"].(record)["dictation"].(record)["enabled"] != true {
		t.Fatal("onboard overrode dictation")
	}
}

const speechPCM = "audio/pcm;rate=16000;bits=16"

func TestSpeechDictation(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/transcriptions" || r.FormValue("language") != "zh" || r.FormValue("model") != "whisper-1" {
			t.Error("wrong endpoint or settings")
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		defer file.Close()
		b, _ := io.ReadAll(file)
		if len(b) != 48 || string(b[:4]) != "RIFF" || string(b[44:]) != "abcd" {
			t.Error("incorrect WAV")
		}
		if calls.Add(1) > 1 {
			http.Error(w, "service secret", 503)
			return
		}
		io.WriteString(w, `{"text":"合成音频测试"}`)
	}))
	defer server.Close()
	set := record{"provider": "openai", "baseUrl": server.URL + "/v1", "language": "zh"}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"features": record{"dictation": record{"stt": set}}}}, "set_daemon_config_response")
	for n := 0; n < 2; n++ {
		if v := rpc(t, c, record{"type": "dictation_stream_start", "dictationId": "sample", "format": speechPCM}, "dictation_stream_ack"); v["ackSeq"] != float64(-1) {
			t.Fatal(v)
		}
		for _, sample := range []struct {
			seq, ack int
			data     string
		}{{1, -1, "cd"}, {1, -1, "cd"}, {0, 1, "ab"}} {
			v := rpc(t, c, record{"type": "dictation_stream_chunk", "dictationId": "sample", "seq": sample.seq, "format": speechPCM, "audio": base64.StdEncoding.EncodeToString([]byte(sample.data))}, "dictation_stream_ack")
			if v["ackSeq"] != float64(sample.ack) {
				t.Fatal(v)
			}
		}
		rpc(t, c, record{"type": "dictation_stream_finish", "dictationId": "sample", "finalSeq": 1}, "dictation_stream_finish_accepted")
		m := receive(t, c)["message"].(record)
		p := m["payload"].(record)
		if n == 0 && (m["type"] != "dictation_stream_final" || p["text"] != "合成音频测试") || n == 1 && (m["type"] != "dictation_stream_error" || p["retryable"] != true || strings.Contains(p["error"].(string), "secret")) {
			t.Fatal(m)
		}
	}
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}

func TestSpeechModels(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	list := func() []any {
		return rpc(t, c, record{"type": "speech.local_models.list.request"}, "speech.local_models.list.response")["models"].([]any)
	}
	ms := list()
	const id = "parakeet-tdt-0.6b-v2-int8"
	m := ms[0].(record)
	if len(ms) < 10 || m["id"] != id || m["isDefault"] != true || m["inUse"] != true || m["status"] != "not_installed" {
		t.Fatal(m)
	}
	if v := rpc(t, c, record{"type": "dictation_stream_start", "format": speechPCM, "dictationId": "test"}, "dictation_stream_error"); v["reasonCode"] != "models_missing" || v["missingModelIds"].([]any)[0] != id {
		t.Fatal(v)
	}
	for op, model := range map[string]string{"download": "../bad", "delete": id} {
		k := "speech.local_models." + op
		if v := rpc(t, c, record{"type": k + ".request", "modelId": model}, k+".response"); v["error"] == nil {
			t.Fatal(v)
		}
	}
}

func TestSpeechVoice(t *testing.T) {
	_, c, other, id := conversation(t, "complete")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/audio/transcriptions":
			io.WriteString(w, `{"text":"synthetic spoken input"}`)
		case "/v1/audio/speech":
			var body record
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["input"] != "Synthetic reply" || body["voice"] != "sample" || body["response_format"] != "pcm" {
				t.Error("wrong spoken reply", body)
			}
			w.Write([]byte{0, 1, 2, 3})
		default:
			t.Error("unexpected speech path")
		}
	}))
	defer server.Close()
	mode := record{"enabled": true, "stt": record{"provider": "openai", "baseUrl": server.URL + "/v1"}, "tts": record{"provider": "openai", "baseUrl": server.URL + "/v1", "voice": "sample"}}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"features": record{"voiceMode": mode}}}, "set_daemon_config_response")
	toggle := func(enable bool) {
		v := rpc(t, c, record{"type": "set_voice_mode", "enabled": enable, "agentId": id}, "set_voice_mode_response")
		if v["accepted"] != true || v["enabled"] != enable {
			t.Fatal(v)
		}
	}
	toggle(true)
	for i := 0; i < 2; i++ {
		send(t, c, record{"type": "session", "message": record{"type": "voice_audio_chunk", "format": speechPCM, "audio": base64.StdEncoding.EncodeToString([]byte(strings.Repeat("ab", 3200))), "isLast": true}})
		for _, kind := range []string{"voice_input_state", "voice_input_state", "transcription_result", "audio_output"} {
			m := receive(t, c)["message"].(record)
			if m["type"] != kind {
				t.Fatal(m)
			}
			if kind == "audio_output" {
				p := m["payload"].(record)
				group, _ := p["groupId"].(string)
				if p["audio"] != "AAECAw==" || group == "" || p["id"] != group+":0" || p["chunkIndex"] != float64(0) || p["isLastChunk"] != true {
					t.Fatal("expected one complete playback group", m)
				}
			}
		}
		send(t, c, record{"type": "session", "message": record{"type": "abort_request"}})
		toggle(false)
		if i == 0 {
			toggle(true)
		}
	}
	rpc(t, other, record{"type": "ping"}, "pong")
}

func provisionSpeechFixtures(t *testing.T, f *fixture) {
	t.Helper()
	dir := filepath.Join(f.home, "speech-tools")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	for kind, name := range map[string]string{"stt": "sherpa-onnx-offline", "tts": "sherpa-onnx-offline-tts"} {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		path := filepath.Join(dir, name)
		if b, e := exec.Command("go", "build", "-o", path, "./testdata/speech").CombinedOutput(); e != nil {
			t.Fatalf("%v %s", e, b)
		}
		data, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		f.ok("daemon", "config", "set", "providers.local."+kind+"Sha256", fmt.Sprintf("%x", sha256.Sum256(data)))
	}
	for model, files := range map[string][]string{"sherpa-onnx-nemo-parakeet-tdt-0.6b-v2-int8": {"encoder.int8.onnx", "decoder.int8.onnx", "joiner.int8.onnx", "tokens.txt"}, "kokoro-en-v0_19": {"model.onnx", "voices.bin", "tokens.txt"}} {
		dir := filepath.Join(f.home, "models", "local-speech", model)
		if e := os.MkdirAll(filepath.Join(dir, "espeak-ng-data"), 0700); e != nil {
			t.Fatal(e)
		}
		for _, filename := range files {
			if e := os.WriteFile(filepath.Join(dir, filename), []byte("fixture"), 0600); e != nil {
				t.Fatal(e)
			}
		}
	}
	f.ok("reload")
}

func TestSpeechOffline(t *testing.T) {
	f, c, _, id := conversation(t, "complete")
	provisionSpeechFixtures(t, f)
	dir := filepath.Join(f.home, "speech-tools")
	set := func(enable bool) {
		rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"features": record{"voiceMode": record{"enabled": enable}}}}, "set_daemon_config_response")
	}
	rpc(t, c, record{"type": "dictation_stream_start", "dictationId": "offline", "format": speechPCM}, "dictation_stream_ack")
	rpc(t, c, record{"type": "dictation_stream_chunk", "dictationId": "offline", "format": speechPCM, "seq": 0, "audio": "AQI="}, "dictation_stream_ack")
	rpc(t, c, record{"type": "dictation_stream_finish", "dictationId": "offline", "finalSeq": 0}, "dictation_stream_finish_accepted")
	if out := receive(t, c)["message"].(record); out["type"] != "dictation_stream_partial" || out["payload"].(record)["text"] != "synthetic spoken input" {
		t.Fatal(out)
	}
	if out := receive(t, c)["message"].(record); out["type"] != "dictation_stream_final" || out["payload"].(record)["text"] != "synthetic spoken input" {
		t.Fatal(out)
	}
	set(true)
	v := rpc(t, c, record{"type": "set_voice_mode", "enabled": true, "agentId": id}, "set_voice_mode_response")
	if v["accepted"] == true {
		send(t, c, record{"type": "session", "message": record{"type": "voice_audio_chunk", "format": speechPCM, "audio": base64.StdEncoding.EncodeToString([]byte(strings.Repeat("ab", 3200))), "isLast": true}})
		for _, kind := range []string{"voice_input_state", "voice_input_state", "transcription_result"} {
			if got := receive(t, c)["message"].(record)["type"]; got != kind {
				t.Fatal(got)
			}
		}
		for i := 0; i < 100; i++ {
			if _, e := os.Stat(filepath.Join(dir, "argv-leak")); e == nil {
				t.Fatal("synthetic reply exposed in process arguments")
			}
			time.Sleep(30 * time.Millisecond)
		}
	}
	if v["accepted"] != false || v["reasonCode"] != "tts_unavailable" || !strings.Contains(fmt.Sprint(v["error"]), "process arguments") {
		t.Fatal(v)
	}
	if _, e := os.Stat(filepath.Join(dir, "argv-leak")); !os.IsNotExist(e) {
		t.Fatal("speech text was passed as argv")
	}
	if scratch, e := filepath.Glob(filepath.Join(filepath.Dir(f.home), "byspace-speech-*")); e != nil || len(scratch) > 0 {
		t.Fatal("speech files retained", scratch, e)
	}
	set(false)
	if v := rpc(t, c, record{"type": "speech.local_models.delete.request", "modelId": "kokoro-en-v0_19"}, "speech.local_models.delete.response"); v["error"] != nil {
		t.Fatal(v)
	}
}

func TestSpeechCancellation(t *testing.T) {
	f, addr := startPrivate(t)
	c, hello := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	caps, _ := hello["capabilities"].(record)
	if caps["voice"] == nil || caps["voice"].(record)["voice"].(record)["enabled"] != false {
		t.Fatal(caps)
	}
	started, cancelled := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(started)
		select {
		case <-r.Context().Done():
			close(cancelled)
		case <-time.After(4 * time.Second):
			io.WriteString(w, `{"text":"stale reply"}`)
		}
	}))
	defer server.Close()
	set := record{"provider": "openai", "baseUrl": server.URL + "/v1"}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"features": record{"dictation": record{"stt": set}}}}, "set_daemon_config_response")
	rpc(t, c, record{"type": "dictation_stream_start", "dictationId": "pending", "format": speechPCM}, "dictation_stream_ack")
	rpc(t, c, record{"type": "dictation_stream_chunk", "dictationId": "pending", "seq": 0, "format": speechPCM, "audio": "AQI="}, "dictation_stream_ack")
	rpc(t, c, record{"type": "dictation_stream_finish", "dictationId": "pending", "finalSeq": 0}, "dictation_stream_finish_accepted")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no speech request")
	}
	send(t, c, record{"type": "session", "message": record{"type": "dictation_stream_cancel", "dictationId": "pending"}})
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("speech request not cancelled")
	}
	rpc(t, c, record{"type": "ping"}, "pong")
}

func TestSpeechOfflineSegments(t *testing.T) {
	f, addr := startPrivate(t)
	provisionSpeechFixtures(t, f)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	other, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	const id = "segments"
	chunk := func(seq int, pcm string) {
		t.Helper()
		rpc(t, c, record{"type": "dictation_stream_chunk", "dictationId": id, "format": speechPCM, "seq": seq, "audio": base64.StdEncoding.EncodeToString([]byte(pcm))}, "dictation_stream_ack")
	}
	expect := func(kind, text string) {
		t.Helper()
		m := receive(t, c)["message"].(record)
		v := m["payload"].(record)
		if m["type"] != "dictation_stream_"+kind || v["dictationId"] != id || v["text"] != text {
			t.Fatal(m)
		}
	}
	rpc(t, c, record{"type": "dictation_stream_start", "dictationId": id, "format": speechPCM}, "dictation_stream_ack")
	chunk(1, strings.Repeat("ab", 120000))
	chunk(1, "cd")
	chunk(0, strings.Repeat("ab", 120000))
	expect("partial", "first segment")
	chunk(2, "cd")
	rpc(t, c, record{"type": "dictation_stream_finish", "dictationId": id, "finalSeq": 2}, "dictation_stream_finish_accepted")
	expect("partial", "first segment synthetic spoken input")
	expect("final", "first segment synthetic spoken input")
	// A quiet tail must not produce a fabricated transcript.
	rpc(t, c, record{"type": "dictation_stream_start", "dictationId": id, "format": speechPCM}, "dictation_stream_ack")
	chunk(0, "\x2b\x01\xd5\xfe") // +299, -299
	rpc(t, c, record{"type": "dictation_stream_finish", "dictationId": id, "finalSeq": 0}, "dictation_stream_finish_accepted")
	expect("final", "")
	// Two individually valid responses exceed the total transcript budget.
	rpc(t, c, record{"type": "dictation_stream_start", "dictationId": id, "format": speechPCM}, "dictation_stream_ack")
	chunk(0, strings.Repeat("xx", 240000))
	expect("partial", strings.Repeat("x", 1<<19))
	chunk(1, strings.Repeat("xx", 240000))
	if m := receive(t, c)["message"].(record); m["type"] != "dictation_stream_error" {
		t.Fatalf("expected transcript limit error, got %v", m["type"])
	}
	rpc(t, other, record{"type": "ping"}, "pong")
}
