package main_test

import (
	"crypto/sha256"
	"encoding/base64"
	le "encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Replace the two embedded release assets at build time only. No test path,
// digest override, or user-supplied shared library exists in the app.
func speechFixtureBuild(t *testing.T) string {
	t.Helper()
	cc, e := exec.LookPath("gcc")
	if e != nil {
		t.Skip("gcc needed for model-free ABI fixture")
	}
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		path := filepath.Join(dir, name)
		if e := os.WriteFile(path, b, 0600); e != nil {
			t.Fatal(e)
		}
		return path
	}
	compile := func(name string, args ...string) []byte {
		path := filepath.Join(dir, name)
		if b, e := exec.Command(cc, append([]string{"-shared", "-fPIC", "-Wl,-soname," + name, "-o", path}, args...)...).CombinedOutput(); e != nil {
			t.Fatalf("%s: %v", b, e)
		}
		b, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	ort := compile("libonnxruntime.so", write("fixture.c", []byte("int ort_fixture(void){return 1;}")))
	api := compile("libsherpa-onnx-c-api.so", "./testdata/tts/fixture.c", "-L"+dir, "-lonnxruntime")
	source := fmt.Sprintf("package daemon\n const ttsORT=%q\nconst ttsAPI=%q\nconst ttsORTHash=%q\nconst ttsAPIHash=%q\n", string(ort), string(api), fmt.Sprintf("%x", sha256.Sum256(ort)), fmt.Sprintf("%x", sha256.Sum256(api)))
	orig, e := filepath.Abs("../../internal/daemon/tts_release_linux_amd64.go")
	if e != nil {
		t.Fatal(e)
	}
	overlay, _ := json.Marshal(record{"Replace": record{orig: write("assets.go", []byte(source))}})
	path := filepath.Join(dir, "byspace")
	cmd := exec.Command("go", "build", "-tags", "byspace_tts", "-overlay", write("overlay.json", overlay), "-o", path, ".")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("%s: %v", b, e)
	}
	return path
}

func TestSpeechNativeOutput(t *testing.T) {
	original := binary
	binary = speechFixtureBuild(t)
	t.Cleanup(func() { binary = original })
	f, c, _, id := conversation(t, "complete")
	provisionSpeechFixtures(t, f)
	set := record{"enabled": true, "tts": record{"provider": "local", "speakerId": 3, "speed": 1.25}}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"features": record{"voiceMode": set}}}, "set_daemon_config_response")
	if v := rpc(t, c, record{"type": "set_voice_mode", "enabled": true, "agentId": id}, "set_voice_mode_response"); v["accepted"] != true {
		t.Fatal(v)
	}
	send(t, c, record{"type": "session", "message": record{"type": "voice_audio_chunk", "format": speechPCM, "audio": base64.StdEncoding.EncodeToString([]byte(strings.Repeat("ab", 3200))), "isLast": true}})
	for _, kind := range []string{"voice_input_state", "voice_input_state", "transcription_result", "audio_output"} {
		m := receive(t, c)["message"].(record)
		if m["type"] != kind {
			t.Fatal(m)
		}
		if kind == "audio_output" {
			p := m["payload"].(record)
			data, err := base64.StdEncoding.DecodeString(p["audio"].(string))
			if err != nil || p["format"] != "wav" || len(data) != 52 || string(data[:4]) != "RIFF" || le.LittleEndian.Uint32(data[24:]) != 22050 || string(data[44:]) != "\x00\x80\x00\x00\x00\x40\xff\x7f" {
				t.Fatalf("invalid generated WAV %x", data)
			}
		}
	}

	// A process outside BySpace cannot request synthesis on a private pipe.
	outside := exec.Command(binary, "__tts")
	outside.Dir = f.home
	outside.Env = []string{}
	outside.Stdin = strings.NewReader(`{"Text":"Synthetic reply","Speaker":3,"Speed":1.25}`)
	if out, err := outside.CombinedOutput(); err == nil || strings.Contains(string(out), "Synthetic reply") {
		t.Fatal("untrusted invocation accepted or logged its input")
	}

	send(t, c, record{"type": "session", "message": record{"type": "abort_request"}})
	rpc(t, c, record{"type": "set_voice_mode", "enabled": false, "agentId": id}, "set_voice_mode_response")
	if e := os.WriteFile(filepath.Join(f.home, "hold-synthetic"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	rpc(t, c, record{"type": "set_voice_mode", "enabled": true, "agentId": id}, "set_voice_mode_response")
	send(t, c, record{"type": "session", "message": record{"type": "voice_audio_chunk", "format": speechPCM, "audio": base64.StdEncoding.EncodeToString([]byte(strings.Repeat("ab", 3200))), "isLast": true}})
	for _, kind := range []string{"voice_input_state", "voice_input_state", "transcription_result"} {
		if m := receive(t, c)["message"].(record); m["type"] != kind {
			t.Fatal(m)
		}
	}
	var pid int
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(f.home, "synthetic-worker.pid"))
		pid, _ = strconv.Atoi(string(b))
		if pid > 0 {
			break
		}
	}
	if pid <= 0 {
		t.Fatal("synthetic worker did not start")
	}
	send(t, c, record{"type": "session", "message": record{"type": "abort_request"}})
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); os.IsNotExist(err) {
			rpc(t, c, record{"type": "ping"}, "pong")
			return
		}
	}
	t.Fatal("voice cancellation did not reap worker")
}
