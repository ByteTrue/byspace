//go:build byspace_tts && !android && (linux || windows)

package daemon

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// The two digests belong to the release build. No RPC, local preference,
// environment setting or runtime path can supply or replace executable code.
var ttsReady = sync.OnceValue(func() bool {
	return len(ttsAPI) > 0 && len(ttsORT) > 0 && speechDigest(ttsAPI) == ttsAPIHash && speechDigest(ttsORT) == ttsORTHash
})

func speechDigest(data string) string {
	h := sha256.New()
	io.Copy(h, strings.NewReader(data))
	return fmt.Sprintf("%x", h.Sum(nil))
}

type speechUtterance struct {
	Text, Model string
	Speaker     int32
	Speed       float32
}

func nativeSpeech(ctx context.Context, home string, site result, text string) ([]byte, error) {
	model := localModel(site, "tts")
	if !ttsReady() || model == nil || !filepath.IsAbs(home) {
		return nil, offlineFailure
	}
	speaker, _ := site["speakerId"].(float64)
	speed, ok := site["speed"].(float64)
	if !ok {
		speed = 1
	}
	if speaker != float64(int32(speaker)) || speaker < 0 || speed <= 0 || speed > math.MaxFloat32 {
		return nil, invalid
	}
	data, e := json.Marshal(speechUtterance{text, model.ID, int32(speaker), float32(speed)})
	if e != nil {
		return nil, invalid
	}
	audio, e := runSpeechWorker(ctx, home, bytes.NewReader(data), audioLimit)
	if e != nil {
		return nil, e
	}
	if len(audio) <= 44 || string(audio[:4]) != "RIFF" || string(audio[8:12]) != "WAVE" || int(binary.LittleEndian.Uint32(audio[40:])) != len(audio)-44 {
		return nil, offlineFailure
	}
	return audio, nil
}

func runSpeechWorker(ctx context.Context, home string, input io.Reader, limit int) ([]byte, error) {
	cmd, e := speechCommand(ctx)
	if e != nil {
		return nil, offlineFailure
	}
	cmd.Dir = home
	cmd.Stdin = input
	cmd.WaitDelay = time.Second
	out, e := cmd.StdoutPipe()
	if e != nil {
		return nil, offlineFailure
	}
	if cmd.Start() != nil {
		return nil, offlineFailure
	}
	audio, e := io.ReadAll(io.LimitReader(out, int64(limit)+1))
	if e != nil || len(audio) > limit {
		cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if waitErr != nil && bytes.Equal(audio, []byte("TABI")) {
		return nil, errSpeechRuntime
	}
	if waitErr != nil && bytes.Equal(audio, []byte("TMOD")) {
		return nil, errSpeechModel
	}
	if waitErr != nil || ctx.Err() != nil || e != nil || len(audio) > limit {
		return nil, offlineFailure
	}
	return audio, nil
}

func serveUtterance() error {
	input := bufio.NewReader(os.Stdin)
	if tag, _ := input.Peek(4); string(tag) == "STT1" {
		return serveRecognition(input)
	}
	data, e := io.ReadAll(io.LimitReader(input, 128<<10))
	var req speechUtterance
	if e != nil || len(data) >= 128<<10 || json.Unmarshal(data, &req) != nil || len(req.Text) > 16000 || strings.TrimSpace(req.Text) == "" || strings.ContainsRune(req.Text, 0) || req.Speaker < 0 || req.Speed <= 0 {
		return invalid
	}
	return serveModel(req.Model, "tts", func(m *speechModel, dir string, lookup speechLookup) ([]byte, error) {
		return renderSpeech(req, m, dir, lookup)
	})
}

func serveModel(id, kind string, render func(*speechModel, string, speechLookup) ([]byte, error)) error {
	m := localModel(result{"provider": "local", "model": id}, kind)
	if m == nil {
		return invalid
	}
	dir := filepath.Join("models", "local-speech", m.ExtractedDir)
	if !m.installed(dir) {
		os.Stdout.WriteString("TMOD")
		return errSpeechModel
	}
	for _, path := range m.RequiredFiles {
		name := filepath.Join(dir, path)
		resolved, e := filepath.EvalSymlinks(name)
		if e != nil || resolved != name {
			return offlineFailure
		}
	}
	audio, e := withSpeechLibrary(func(lookup speechLookup) ([]byte, error) { return render(m, dir, lookup) })
	if e == errSpeechRuntime {
		os.Stdout.WriteString("TABI")
	}
	if e == errSpeechModel {
		os.Stdout.WriteString("TMOD")
	}
	if e != nil {
		return e
	}
	_, e = os.Stdout.Write(audio)
	return e
}

type speechLookup func(string) (uintptr, error)
type speechRender func(speechLookup) ([]byte, error)

func speechVersionOK(version, revision string) bool {
	return version == "1.12.28" && revision == "86d3d00e"
}

func renderSpeech(req speechUtterance, m *speechModel, dir string, lookup speechLookup) ([]byte, error) {
	var version, revision func() string
	var create func(*ttsConfig) uintptr
	var generate func(uintptr, string, int32, float32) *ttsAudio
	var freeSamples func(*ttsAudio)
	var destroy func(uintptr)
	for name, target := range map[string]any{"GetVersionStr": &version, "GetGitSha1": &revision, "CreateOfflineTts": &create, "OfflineTtsGenerate": &generate, "DestroyOfflineTtsGeneratedAudio": &freeSamples, "DestroyOfflineTts": &destroy} {
		addr, e := lookup("SherpaOnnx" + name)
		if e != nil {
			return nil, errSpeechRuntime
		}
		purego.RegisterFunc(target, addr)
	}
	if !speechVersionOK(version(), revision()) {
		return nil, errSpeechRuntime
	}
	config := speechModelConfig(m, dir)
	h := create(&config)
	if h == 0 {
		return nil, errSpeechModel
	}
	defer runtime.KeepAlive(&config)
	defer destroy(h)
	out := generate(h, req.Text, req.Speaker, req.Speed)
	if out == nil {
		return nil, offlineFailure
	}
	defer freeSamples(out)
	if out.N <= 0 || out.N > (audioLimit-44)/2 || out.Samples == nil || out.Rate < 8000 || out.Rate > 192000 {
		return nil, offlineFailure
	}
	pcm := make([]byte, int(out.N)*2)
	for i, sample := range unsafe.Slice(out.Samples, out.N) {
		if math.IsNaN(float64(sample)) || math.IsInf(float64(sample), 0) {
			return nil, offlineFailure
		}
		value := int16(max(-32768, min(32767, math.Round(float64(sample)*32768))))
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(value))
	}
	return wavAtRate(pcm, uint32(out.Rate)), nil
}

func speechModelConfig(m *speechModel, dir string) ttsConfig {
	ptr := func(s string) *int8 {
		if s == "" {
			return nil
		}
		return (*int8)(unsafe.Pointer(unsafe.StringData(s + "\x00")))
	}
	file := func(key string) *int8 {
		v := str(m.Engine[key])
		if v == "" {
			return nil
		}
		return ptr(filepath.Join(dir, v))
	}
	multi := func(key string) *int8 {
		var files []string
		for _, v := range array(m.Engine[key]) {
			files = append(files, filepath.Join(dir, str(v)))
		}
		return ptr(strings.Join(files, ","))
	}
	c := ttsConfig{Max_num_sentences: 1, Rule_fsts: multi("ruleFsts")}
	c.Model.Threads = 1
	c.Model.Provider = ptr("cpu")
	switch m.Engine["family"] {
	case "kokoro":
		c.Model.Kokoro = ttsKokoro{Model: file("model"), Tokens: file("tokens"), Data_dir: file("dataDir"), Voices: file("voices"), Length_scale: 1, Lexicon: multi("lexicons"), Dict_dir: file("dictDir")}
	case "kitten":
		c.Model.Kitten = ttsKitten{Model: file("model"), Tokens: file("tokens"), Data_dir: file("dataDir"), Voices: file("voices"), Length_scale: 1}
	case "vits":
		c.Model.Vits = ttsVits{Model: file("model"), Tokens: file("tokens"), Data_dir: file("dataDir"), Length_scale: 1}
	}
	return c
}
