//go:build byspace_tts && byspace_speech_download

package daemon

import (
	"bytes"
	"context"
	"encoding/binary"
	"path/filepath"
	"testing"
	"time"
)

// Explicit opt-in because the normal installer fetches a 21 MiB pinned model.
func TestWindowsSpeechOutput(t *testing.T) {
	home := t.TempDir()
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
}
