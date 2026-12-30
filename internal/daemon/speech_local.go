package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// The operator supplies the official offline tool and pins its digest via
// local CLI config. Neither a workspace nor a speech RPC selects a command.
// No inference runs in the daemon process or inherits its environment.
type speechTool struct {
	binary, hash, dir string
	model             *speechModel
}

func (a *access) audioSite(feature, kind string) result {
	s := a.speechSite(feature, kind)
	m := localModel(s, kind)
	if m == nil {
		return s
	}
	name := "sherpa-onnx-offline"
	if kind == "tts" {
		name += "-tts"
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	digest, _ := a.relay.live.Value("providers.local." + kind + "Sha256")
	if b, err := hex.DecodeString(str(digest)); err == nil && len(b) == 32 {
		s["tool"] = &speechTool{filepath.Join(a.home, "speech-tools", name), strings.ToLower(str(digest)), a.modelPath(m), m}
	}
	return s
}
func speechAvailable(s result, kind string) bool {
	return s["tool"] != nil || speechEndpoint(s, kind) != ""
}

func (t *speechTool) args(s result) []string {
	engine := t.model.Engine
	family := str(engine["family"])
	file := func(k string) string { return filepath.Join(t.dir, str(engine[k])) }
	multi := func(k string) string {
		var paths []string
		for _, v := range array(engine[k]) {
			paths = append(paths, filepath.Join(t.dir, str(v)))
		}
		return strings.Join(paths, ",")
	}
	args := []string{"--num-threads=1"}
	add := func(k, v string) {
		if v != "" {
			args = append(args, "--"+k+"="+v)
		}
	}
	if t.model.Kind == "tts" {
		for _, k := range []string{"model", "tokens", "voices", "dataDir", "dictDir"} {
			if engine[k] != nil {
				add(family+"-"+strings.Replace(k, "Dir", "-dir", 1), file(k))
			}
		}
		add(family+"-lexicon", multi("lexicons"))
		add("rule-fsts", multi("ruleFsts"))
		if n, ok := s["speakerId"].(float64); ok {
			add("sid", strconv.Itoa(int(n)))
		}
		if n, ok := s["speed"].(float64); ok {
			add("speed", strconv.FormatFloat(n, 'f', -1, 64))
		}
		return args
	}
	add("tokens", file("tokens"))
	switch family {
	case "transducer":
		for _, key := range []string{"encoder", "decoder", "joiner"} {
			add(key, file(key))
		}
		add("model-type", "nemo_transducer")
	case "whisper":
		add("whisper-encoder", file("encoder"))
		add("whisper-decoder", file("decoder"))
		if lang := str(s["language"]); lang != "auto" {
			add("whisper-language", lang)
		}
	case "sense_voice", "nemo_ctc", "dolphin":
		add(strings.ReplaceAll(family, "_", "-")+"-model", file("model"))
	}
	return args
}

var offlineFailure = errors.New("Local speech tool unavailable or failed")

func (t *speechTool) run(ctx context.Context, s result, pcm []byte, text string) ([]byte, error) {
	f, e := os.Open(t.binary)
	if e != nil {
		return nil, offlineFailure
	}
	hash := sha256.New()
	_, e = io.Copy(hash, f)
	f.Close()
	if e != nil || hex.EncodeToString(hash.Sum(nil)) != t.hash || !t.model.installed(t.dir) || ctx.Err() != nil {
		return nil, offlineFailure
	}
	dir, e := os.MkdirTemp("", "byspace-speech-")
	if e != nil {
		return nil, offlineFailure
	}
	defer os.RemoveAll(dir)
	audio := filepath.Join(dir, "audio.wav")
	args := t.args(s)
	if t.model.Kind == "tts" {
		if strings.HasPrefix(strings.TrimSpace(text), "-") {
			return nil, offlineFailure
		}
		args = append(args, "--output-filename="+audio, text)
	} else {
		if os.WriteFile(audio, wav(pcm), 0600) != nil {
			return nil, offlineFailure
		}
		args = append(args, audio)
	}
	cmd := exec.CommandContext(ctx, t.binary, args...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "USERPROFILE=" + dir, "TMPDIR=" + dir, "TMP=" + dir, "TEMP=" + dir}
	cmd.WaitDelay = time.Second
	var output bytes.Buffer
	cmd.Stdout = &limitedSpeechOutput{&output}
	if cmd.Run() != nil || ctx.Err() != nil {
		return nil, offlineFailure
	}
	if t.model.Kind == "tts" {
		file, e := os.Open(audio)
		if e != nil {
			return nil, offlineFailure
		}
		defer file.Close()
		b, e := io.ReadAll(io.LimitReader(file, audioLimit+1))
		if e != nil || len(b) > audioLimit || len(b) < 44 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
			return nil, offlineFailure
		}
		return b, nil
	}
	for _, line := range bytes.Split(output.Bytes(), []byte{'\n'}) {
		var result struct{ Text *string }
		if json.Unmarshal(line, &result) == nil && result.Text != nil {
			return []byte(strings.TrimSpace(*result.Text)), nil
		}
	}
	return nil, offlineFailure
}

type limitedSpeechOutput struct{ buf *bytes.Buffer }

func (o *limitedSpeechOutput) Write(b []byte) (int, error) {
	if o.buf.Len()+len(b) > 1<<20 {
		return 0, fmt.Errorf("Local speech response too large")
	}
	return o.buf.Write(b)
}
