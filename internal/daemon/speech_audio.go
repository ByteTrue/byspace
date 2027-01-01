package daemon

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
)

const speechPCM = "audio/pcm;rate=16000;bits=16"
const audioLimit = 16 << 20

func wav(pcm []byte) []byte { return wavAtRate(pcm, 16000) }
func wavAtRate(pcm []byte, rate uint32) []byte {
	b := bytes.NewBuffer(make([]byte, 0, 44+len(pcm)))
	b.WriteString("RIFF")
	binary.Write(b, binary.LittleEndian, uint32(36+len(pcm)))
	b.WriteString("WAVEfmt ")
	binary.Write(b, binary.LittleEndian, []uint32{16, 65537, rate, 2 * rate, 16<<16 | 2})
	b.WriteString("data")
	binary.Write(b, binary.LittleEndian, uint32(len(pcm)))
	b.Write(pcm)
	return b.Bytes()
}

func speechEndpoint(s result, kind string) string {
	if s["provider"] != "openai" {
		return ""
	}
	base := str(s["baseUrl"])
	if base == "" && kind == "stt" && str(s["apiKey"]) != "" {
		base = "https://api.openai.com/v1"
	}
	u := speechURL(base)
	if u == nil || strings.EqualFold(u.Hostname(), "api.openai.com") && (kind == "tts" || str(s["apiKey"]) == "") {
		return ""
	}
	return strings.TrimRight(base, "/")
}

// Only this site receives audio. No environment keys, ambient proxy, cookies,
// redirect following, retry to another origin, or upstream error bodies.
func postSpeech(ctx context.Context, s result, kind, content string, body io.Reader, limit int64) ([]byte, error) {
	endpoint := speechEndpoint(s, kind)
	if endpoint == "" {
		return nil, errors.New("Speech provider unavailable")
	}
	path := "/audio/transcriptions"
	if kind == "tts" {
		path = "/audio/speech"
	}
	req, e := http.NewRequestWithContext(ctx, "POST", endpoint+path, body)
	if e != nil {
		return nil, invalid
	}
	req.Header.Set("Content-Type", content)
	if key := str(s["apiKey"]); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Do(req)
	if e != nil {
		return nil, errors.New("Speech service unreachable")
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return nil, fmt.Errorf("Speech service returned HTTP %d", res.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if e != nil || int64(len(b)) > limit || len(b) == 0 {
		return nil, errors.New("Invalid speech response")
	}
	return b, nil
}

func transcribe(ctx context.Context, s result, pcm []byte) (string, error) {
	if tool, ok := s["tool"].(speechRecognizer); ok {
		out, err := tool.recognize(ctx, s, pcm)
		return string(out), err
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	model := str(s["model"])
	if model == "" {
		model = "whisper-1"
		if u := speechURL(speechEndpoint(s, "stt")); u != nil && strings.EqualFold(u.Hostname(), "api.openai.com") {
			model = "gpt-transcribe"
		}
	}
	w.WriteField("model", model)
	w.WriteField("response_format", "json")
	if lang := str(s["language"]); lang != "" {
		w.WriteField("language", lang)
	}
	file, e := w.CreateFormFile("file", "audio.wav")
	if e != nil {
		return "", invalid
	}
	file.Write(wav(pcm))
	w.Close()
	b, e := postSpeech(ctx, s, "stt", w.FormDataContentType(), &body, 1<<20)
	if e != nil {
		return "", e
	}
	var res struct{ Text *string }
	if json.Unmarshal(b, &res) != nil || res.Text == nil {
		return "", errors.New("Invalid transcription response")
	}
	return strings.TrimSpace(*res.Text), nil
}
