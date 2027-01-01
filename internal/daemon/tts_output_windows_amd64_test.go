//go:build byspace_tts && byspace_speech_download

package daemon

import (
	"bytes"
	"context"
	"encoding/binary"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/config"
)

// Explicit opt-in because the normal installer fetches a 21 MiB pinned model.
func TestWindowsSpeechOutput(t *testing.T) {
	synthesizeTestPhrase(t, t.TempDir())
}

func synthesizeTestPhrase(t *testing.T, home string) []byte {
	t.Helper()
	site := result{"provider": "local", "model": "piper-en-gb-alba"}
	model := localModel(site, "tts")
	dir := filepath.Join(home, "models", "local-speech", model.ExtractedDir)
	if err := model.install(t.Context(), dir, &modelDownload{}, func() {}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	audio, err := nativeSpeech(ctx, home, site, "This is a local speech test.")
	if err != nil {
		t.Fatal(err)
	}
	if len(audio) < 44 || string(audio[:4]) != "RIFF" || string(audio[8:12]) != "WAVE" ||
		int(binary.LittleEndian.Uint32(audio[40:])) != len(audio)-44 || binary.LittleEndian.Uint16(audio[34:]) != 16 {
		t.Fatalf("invalid WAV (%d bytes)", len(audio))
	}
	rate := int(binary.LittleEndian.Uint32(audio[24:]))
	if rate < 8000 || len(audio)-44 < rate || len(bytes.Trim(audio[44:], "\x00")) < rate {
		t.Fatalf("empty or truncated audio (%d bytes at %d Hz)", len(audio), rate)
	}
	t.Logf("synthesized %d PCM bytes at %d Hz", len(audio)-44, rate)
	return audio
}

// Also downloads Parakeet Small (108 MB). No microphone or remote inference.
func TestWindowsSpeechRoundTrip(t *testing.T) {
	home := t.TempDir()
	a := access{home: home}
	a.relay.live = &config.Live{Overrides: result{"features.dictation.stt": result{"provider": "local", "model": "parakeet-tdt-110m-en-int8"}}}
	site := a.audioSite("dictation", "stt")
	if !speechAvailable(site, "stt") {
		t.Fatal("bundled recognizer unavailable")
	}
	m := localModel(site, "stt")
	if err := m.install(t.Context(), a.modelPath(m), &modelDownload{}, func() {}); err != nil {
		t.Fatal(err)
	}
	wav := synthesizeTestPhrase(t, home)
	rate := int(binary.LittleEndian.Uint32(wav[24:]))
	pcm := make([]byte, 0, len(wav))
	for i := 0; ; i++ {
		offset := 44 + 2*(i*rate/16000)
		if offset+2 > len(wav) {
			break
		}
		pcm = append(pcm, wav[offset:offset+2]...)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	got, err := transcribe(ctx, site, pcm)
	if err != nil || !strings.Contains(strings.ToLower(got), "speech test") {
		t.Fatalf("transcription %q, error %v", got, err)
	}
	t.Logf("transcription %q", got)
}
