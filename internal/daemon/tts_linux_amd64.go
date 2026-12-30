//go:build !android && byspace_tts

package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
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
	cmd := exec.CommandContext(ctx, "/proc/self/exe", "__tts")
	cmd.Dir = home
	cmd.Env = []string{}
	cmd.Stdin = bytes.NewReader(data)
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &unix.SysProcAttr{Pdeathsig: unix.SIGKILL}
	out, e := cmd.StdoutPipe()
	if e != nil {
		return nil, offlineFailure
	}
	if cmd.Start() != nil {
		return nil, offlineFailure
	}
	audio, e := io.ReadAll(io.LimitReader(out, audioLimit+1))
	if e != nil || len(audio) > audioLimit {
		cmd.Process.Kill()
	}
	if cmd.Wait() != nil || ctx.Err() != nil || e != nil || len(audio) > audioLimit || len(audio) <= 44 || string(audio[:4]) != "RIFF" || string(audio[8:12]) != "WAVE" || int(binary.LittleEndian.Uint32(audio[40:])) != len(audio)-44 {
		return nil, offlineFailure
	}
	return audio, nil
}

// Only the original executable can start a worker. It gets one request over
// inherited anonymous pipes, no configurable library path and no listener.
func ServeTTS() error {
	for _, fd := range []string{"0", "1"} {
		name, e := os.Readlink("/proc/self/fd/" + fd)
		if e != nil || !strings.HasPrefix(name, "pipe:[") {
			return offlineFailure
		}
	}
	parent, e := os.Stat(fmt.Sprintf("/proc/%d/exe", os.Getppid()))
	self, err := os.Stat("/proc/self/exe")
	if e != nil || err != nil || !os.SameFile(parent, self) || !ttsReady() {
		return offlineFailure
	}
	// PR_SET_NO_NEW_PRIVS applies to the calling thread and its descendants.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) != nil || unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) != nil {
		return offlineFailure
	}
	data, e := io.ReadAll(io.LimitReader(os.Stdin, 128<<10))
	var req speechUtterance
	if e != nil || len(data) >= 128<<10 || json.Unmarshal(data, &req) != nil || len(req.Text) > 16000 || strings.TrimSpace(req.Text) == "" || strings.ContainsRune(req.Text, 0) || req.Speaker < 0 || req.Speed <= 0 {
		return invalid
	}
	m := localModel(result{"provider": "local", "model": req.Model}, "tts")
	if m == nil {
		return invalid
	}
	dir := filepath.Join("models", "local-speech", m.ExtractedDir)
	if !m.installed(dir) {
		return offlineFailure
	}
	for _, path := range m.RequiredFiles {
		name := filepath.Join(dir, path)
		resolved, e := filepath.EvalSymlinks(name)
		if e != nil || resolved != name {
			return offlineFailure
		}
	}
	audio, e := renderSpeech(req, m, dir)
	if e != nil {
		return e
	}
	_, e = os.Stdout.Write(audio)
	return e
}

// Use sealed anonymous files. Preloading ORT by its SONAME satisfies the
// API library's dependency without extracting shared objects into a workspace.
func loadSpeechLibrary(data string) (uintptr, *os.File, error) {
	fd, e := unix.MemfdCreate("byspace-speech", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if e != nil {
		return 0, nil, offlineFailure
	}
	f := os.NewFile(uintptr(fd), "speech")
	if _, e = f.WriteString(data); e != nil {
		f.Close()
		return 0, nil, offlineFailure
	}
	if _, e = unix.FcntlInt(f.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_SEAL|unix.F_SEAL_WRITE|unix.F_SEAL_SHRINK|unix.F_SEAL_GROW); e != nil {
		f.Close()
		return 0, nil, offlineFailure
	}
	h, e := purego.Dlopen(fmt.Sprintf("/proc/self/fd/%d", fd), purego.RTLD_NOW|purego.RTLD_LOCAL)
	if e != nil {
		f.Close()
		return 0, nil, offlineFailure
	}
	return h, f, nil
}

func renderSpeech(req speechUtterance, m *speechModel, dir string) ([]byte, error) {
	ort, of, e := loadSpeechLibrary(ttsORT)
	if e != nil {
		return nil, e
	}
	defer of.Close()
	defer purego.Dlclose(ort)
	api, af, e := loadSpeechLibrary(ttsAPI)
	if e != nil {
		return nil, e
	}
	defer af.Close()
	defer purego.Dlclose(api)
	var version, revision func() string
	var create func(*ttsConfig) uintptr
	var generate func(uintptr, string, int32, float32) *ttsAudio
	var freeSamples func(*ttsAudio)
	var destroy func(uintptr)
	for name, target := range map[string]any{"GetVersionStr": &version, "GetGitSha1": &revision, "CreateOfflineTts": &create, "OfflineTtsGenerate": &generate, "DestroyOfflineTtsGeneratedAudio": &freeSamples, "DestroyOfflineTts": &destroy} {
		addr, e := purego.Dlsym(api, "SherpaOnnx"+name)
		if e != nil {
			return nil, offlineFailure
		}
		purego.RegisterFunc(target, addr)
	}
	if version() != "1.12.28" || revision() != "86d3d00e" {
		return nil, offlineFailure
	}
	config := speechModelConfig(m, dir)
	h := create(&config)
	if h == 0 {
		return nil, offlineFailure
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
