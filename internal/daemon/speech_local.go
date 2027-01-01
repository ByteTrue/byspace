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
	"strings"
	"time"
)

var errSpeechRuntime = errors.New("Local speech runtime could not load the verified Sherpa ONNX 1.12.28 libraries")
var errSpeechModel = errors.New("Local speech model is missing or incompatible")

const localTTSUnavailable = "Verified local speech synthesis runtime unavailable. BySpace will not pass replies in process arguments."

// Both recognizers participate in the same silence detection, segmentation
// and incremental result handling in the dictation stream.
type speechRecognizer interface {
	recognize(context.Context, result, []byte) ([]byte, error)
}

type bundledRecognizer string

func (home bundledRecognizer) recognize(ctx context.Context, site result, pcm []byte) ([]byte, error) {
	text, err := nativeTranscription(ctx, string(home), site, pcm)
	return []byte(text), err
}

// An operator can explicitly pin an external recognition tool via
// local CLI config. Neither a workspace nor a speech RPC selects a command.
// No inference runs in the daemon process or inherits its environment.
type speechTool struct {
	binary, hash, dir string
	model             *speechModel
}

func (a *access) audioSite(feature, kind string) result {
	s := a.speechSite(feature, kind)
	m := localModel(s, kind)
	if kind != "stt" || m == nil {
		return s
	}
	name := "sherpa-onnx-offline"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	digest, configured := a.relay.live.Value("providers.local.sttSha256")
	if !configured && ttsReady() {
		s["tool"] = bundledRecognizer(a.home)
		return s
	}
	if b, err := hex.DecodeString(str(digest)); err == nil && len(b) == 32 {
		s["tool"] = &speechTool{filepath.Join(a.home, "speech-tools", name), strings.ToLower(str(digest)), a.modelPath(m), m}
	}
	return s
}
func speechAvailable(s result, kind string) bool {
	return kind == "tts" && localModel(s, kind) != nil && ttsReady() || s["tool"] != nil || speechEndpoint(s, kind) != ""
}

func (t *speechTool) args(s result) []string {
	engine := t.model.Engine
	family := str(engine["family"])
	file := func(k string) string { return filepath.Join(t.dir, str(engine[k])) }
	args := []string{"--num-threads=1"}
	add := func(k, v string) {
		if v != "" {
			args = append(args, "--"+k+"="+v)
		}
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

func (t *speechTool) recognize(ctx context.Context, s result, pcm []byte) ([]byte, error) {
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
	if os.WriteFile(audio, wav(pcm), 0600) != nil {
		return nil, offlineFailure
	}
	args = append(args, audio)
	cmd := exec.CommandContext(ctx, t.binary, args...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "USERPROFILE=" + dir, "TMPDIR=" + dir, "TMP=" + dir, "TEMP=" + dir}
	cmd.WaitDelay = time.Second
	var output bytes.Buffer
	cmd.Stdout = &limitedSpeechOutput{&output}
	if cmd.Run() != nil || ctx.Err() != nil {
		return nil, offlineFailure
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
