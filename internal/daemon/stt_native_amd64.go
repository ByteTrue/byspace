//go:build byspace_tts && !android && (linux || windows)

package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
	"unsafe"

	"github.com/ebitengine/purego"
)

// STT1, catalog ID, newline, then mono 16 kHz signed PCM. Only private
// worker pipes carry these bytes. The worker resolves all paths locally.
func nativeTranscription(ctx context.Context, home string, site result, pcm []byte) (string, error) {
	m := localModel(site, "stt")
	if m == nil || !filepath.IsAbs(home) || len(pcm) == 0 || len(pcm) > audioLimit || len(pcm)%2 != 0 {
		return "", invalid
	}
	input := io.MultiReader(strings.NewReader("STT1"+m.ID+"\n"), bytes.NewReader(pcm))
	data, err := runSpeechWorker(ctx, home, input, 1<<20)
	if err != nil {
		return "", err
	}
	text, ok := bytes.CutPrefix(data, []byte("TEXT"))
	if !ok || !utf8.Valid(text) {
		return "", offlineFailure
	}
	return strings.TrimSpace(string(text)), nil
}

func serveRecognition(input *bufio.Reader) error {
	header, err := input.ReadSlice('\n')
	if err != nil || len(header) <= 5 || len(header) > 256 {
		return invalid
	}
	id := string(header[4 : len(header)-1])
	pcm, err := io.ReadAll(io.LimitReader(input, audioLimit+1))
	if err != nil || len(pcm) == 0 || len(pcm) > audioLimit || len(pcm)%2 != 0 {
		return invalid
	}
	return serveModel(id, "stt", func(m *speechModel, dir string, lookup speechLookup) ([]byte, error) {
		return recognizePCM(m, dir, lookup, pcm)
	})
}

// SherpaOnnxOfflineRecognizerConfig, sherpa-onnx 1.12.28 c-api.h
// (956af8f686f37bd5b06eeb94e25085a574f36329). Unused fields stay zero.
// Offsets are for the amd64 C ABI, including nested struct padding.
type recognitionConfig struct {
	Rate, Features                                               int32
	Encoder, Decoder, Joiner                                     *byte
	_                                                            [8]byte
	NemoCTC                                                      *byte
	WhisperEncoder, WhisperDecoder, WhisperLanguage, WhisperTask *byte
	_                                                            [24]byte
	Tokens                                                       *byte
	Threads                                                      int32
	_                                                            int32
	Provider, ModelType                                          *byte
	_                                                            [24]byte
	SenseVoice, SenseLanguage                                    *byte
	UseITN                                                       int32
	_                                                            [60]byte
	Dolphin                                                      *byte
	_                                                            [184]byte
	Decoding                                                     *byte
	MaxActivePaths                                               int32
	_                                                            [68]byte
}

func recognitionModel(m *speechModel, dir string) (*recognitionConfig, error) {
	ptr := func(s string) *byte { return unsafe.StringData(s + "\x00") }
	file := func(k string) *byte { return ptr(filepath.Join(dir, str(m.Engine[k]))) }
	c := &recognitionConfig{Rate: 16000, Features: 80, Threads: 1, Tokens: file("tokens"), Provider: ptr("cpu"), Decoding: ptr("greedy_search"), MaxActivePaths: 4}
	switch m.Engine["family"] {
	case "transducer":
		c.Encoder, c.Decoder, c.Joiner = file("encoder"), file("decoder"), file("joiner")
		c.ModelType = ptr("nemo_transducer")
	case "whisper":
		c.WhisperEncoder, c.WhisperDecoder = file("encoder"), file("decoder")
		c.WhisperLanguage, c.WhisperTask = ptr(""), ptr("transcribe")
	case "sense_voice":
		c.SenseVoice, c.SenseLanguage, c.UseITN = file("model"), ptr(""), 1
	case "nemo_ctc":
		c.NemoCTC = file("model")
	case "dolphin":
		c.Dolphin = file("model")
	default:
		return nil, errSpeechModel
	}
	return c, nil
}

func recognizePCM(m *speechModel, dir string, lookup speechLookup, pcm []byte) ([]byte, error) {
	var version, revision func() string
	var create func(*recognitionConfig) uintptr
	var stream func(uintptr) uintptr
	var destroy, freeStream func(uintptr)
	var accept func(uintptr, int32, *float32, int32)
	var decode func(uintptr, uintptr)
	type recognitionResult struct{ Text *byte }
	var read func(uintptr) *recognitionResult
	var freeResult func(*recognitionResult)
	for name, target := range map[string]any{
		"GetVersionStr": &version, "GetGitSha1": &revision,
		"CreateOfflineRecognizer": &create, "DestroyOfflineRecognizer": &destroy,
		"CreateOfflineStream": &stream, "DestroyOfflineStream": &freeStream,
		"AcceptWaveformOffline": &accept, "DecodeOfflineStream": &decode,
		"GetOfflineStreamResult": &read, "DestroyOfflineRecognizerResult": &freeResult,
	} {
		addr, err := lookup("SherpaOnnx" + name)
		if err != nil || addr == 0 {
			return nil, errSpeechRuntime
		}
		purego.RegisterFunc(target, addr)
	}
	if !speechVersionOK(version(), revision()) {
		return nil, errSpeechRuntime
	}
	config, err := recognitionModel(m, dir)
	if err != nil {
		return nil, err
	}
	handle := create(config)
	if handle == 0 {
		return nil, errSpeechModel
	}
	defer runtime.KeepAlive(config)
	defer destroy(handle)
	s := stream(handle)
	if s == 0 {
		return nil, offlineFailure
	}
	defer freeStream(s)
	samples := make([]float32, len(pcm)/2)
	for i := range samples {
		samples[i] = float32(int16(binary.LittleEndian.Uint16(pcm[i*2:]))) / 32768
	}
	accept(s, 16000, &samples[0], int32(len(samples)))
	decode(handle, s)
	runtime.KeepAlive(samples)
	out := read(s)
	if out == nil {
		return nil, offlineFailure
	}
	defer freeResult(out)
	if out.Text == nil {
		return nil, offlineFailure
	}
	for n := 0; n <= (1<<20)-4; n++ {
		if *(*byte)(unsafe.Add(unsafe.Pointer(out.Text), n)) == 0 {
			return append([]byte("TEXT"), unsafe.Slice(out.Text, n)...), nil
		}
	}
	return nil, offlineFailure
}
