//go:build byspace_tts

package daemon

import (
	"os"
	"testing"

	"github.com/ebitengine/purego"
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
