//go:build byspace_tts

package daemon

import (
	"os"
	"strings"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"

	"github.com/ByteTrue/byspace/internal/config"
)

// Run the same private worker entry when nativeSpeech reexecutes this test binary.
func init() {
	if len(os.Args) == 2 && os.Args[1] == "__tts" {
		if ServeTTS() != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}

func TestWindowsRecognitionConfig(t *testing.T) {
	// Offsets checked against offsetof(SherpaOnnxOfflineRecognizerConfig, ...)
	// compiled with the Windows x64 SDK for the pinned c-api.h.
	var c recognitionConfig
	if unsafe.Sizeof(c) != 512 || unsafe.Offsetof(c.Encoder) != 8 || unsafe.Offsetof(c.NemoCTC) != 40 || unsafe.Offsetof(c.WhisperEncoder) != 48 ||
		unsafe.Offsetof(c.Tokens) != 104 || unsafe.Offsetof(c.Threads) != 112 || unsafe.Offsetof(c.Provider) != 120 || unsafe.Offsetof(c.ModelType) != 128 ||
		unsafe.Offsetof(c.SenseVoice) != 160 || unsafe.Offsetof(c.Dolphin) != 240 || unsafe.Offsetof(c.Decoding) != 432 || unsafe.Offsetof(c.MaxActivePaths) != 440 {
		t.Fatal("invalid offline recognizer layout")
	}
	for i := range speechModels {
		m := &speechModels[i]
		if m.Kind != "stt-offline" {
			continue
		}
		if _, err := recognitionModel(m, "models"); err != nil {
			t.Fatal(m.ID, err)
		}
	}
	a := access{home: t.TempDir()}
	a.relay.live = &config.Live{Overrides: result{}}
	s := a.audioSite("dictation", "stt")
	if _, ok := s["tool"].(bundledRecognizer); !ok || !speechAvailable(s, "stt") {
		t.Fatal("missing built-in recognizer")
	}
	if _, err := transcribe(t.Context(), s, []byte{0}); err != invalid {
		t.Fatal("accepted incomplete PCM")
	}
	if _, err := transcribe(t.Context(), s, []byte{0, 0}); err != errSpeechModel {
		t.Fatal("missing model", err)
	}
	a.relay.live.Overrides["providers.local.sttSha256"] = strings.Repeat("a", 64)
	s = a.audioSite("voiceMode", "stt")
	if _, ok := s["tool"].(*speechTool); !ok {
		t.Fatal("overrode explicitly configured recognizer")
	}
}

func TestWindowsSpeechRuntime(t *testing.T) {
	if !ttsReady() {
		t.Fatal("incorrect embedded DLLs")
	}
	_, err := withSpeechLibrary(func(lookup speechLookup) ([]byte, error) {
		for _, name := range []string{"CreateOfflineTts", "OfflineTtsGenerate", "DestroyOfflineTtsGeneratedAudio", "DestroyOfflineTts", "GetVersionStr", "GetGitSha1"} {
			addr, e := lookup("SherpaOnnx" + name)
			if e != nil || addr == 0 {
				t.Fatal(name, e)
			}
			if name == "GetVersionStr" || name == "GetGitSha1" {
				var read func() string
				purego.RegisterFunc(&read, addr)
				t.Log(name, read())
				if name == "GetVersionStr" && read() != "1.12.28" || name == "GetGitSha1" && read() != "86d3d00e" {
					t.Error("unexpected Sherpa build")
				}
			}
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWindowsSpeechMissingModel(t *testing.T) {
	audio, e := nativeSpeech(t.Context(), t.TempDir(), result{"provider": "local", "model": "kokoro-int8-multi-lang-v1_1"}, "你好。Hello.")
	t.Log(e)
	if len(audio) != 0 || e != errSpeechModel {
		t.Fatal("worker did not report missing model")
	}
}

func TestWindowsSpeechRejectMismatches(t *testing.T) {
	if speechVersionOK("1.12.27", "86d3d00e") || speechVersionOK("1.12.28", "wrong") {
		t.Fatal("accepted different ABI")
	}
	if _, err := renderSpeech(speechUtterance{}, nil, "", func(string) (uintptr, error) { return 0, os.ErrNotExist }); err != errSpeechRuntime {
		t.Fatal(err)
	}
	f, err := os.CreateTemp(t.TempDir(), "wrong")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if matchesSpeechFile(f, ttsAPIHash) {
		t.Fatal("accepted invalid image")
	}
}
