package daemon

import (
	"io"
	"strings"
	"testing"
)

func TestSpeechPinnedArchive(t *testing.T) {
	model := localModel(result{"provider": "local", "model": "kokoro-int8-multi-lang-v1_1"}, "tts")
	if model == nil {
		t.Fatal("missing Kokoro model")
	}
	// Reject a changed release before reading its body. Unknown lengths must
	// still pass the byte limit and checksum before any extraction.
	body := strings.NewReader("changed")
	if model.receiveArchive(io.Discard, body, model.DownloadSizeBytes+1, &modelDownload{}) != errSpeechArchive || body.Len() != 7 {
		t.Fatal("read mismatched release")
	}
	tiny := speechModel{DownloadSizeBytes: 3, SHA256: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}
	for _, s := range []string{"abc", "ab", "abcd", "abd"} {
		err := tiny.receiveArchive(io.Discard, strings.NewReader(s), -1, &modelDownload{})
		if (err == nil) != (s == "abc") {
			t.Fatalf("%s: %v", s, err)
		}
	}
}
