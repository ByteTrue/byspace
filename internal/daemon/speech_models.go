package daemon

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Snapshot of listSherpaOnnxModels() in upstream model-catalog.ts, including
// the pinned archive sizes and hashes. RPC callers can supply only an ID.
//
//go:embed speech_models.json
var speechCatalog []byte

type speechModel struct {
	ID, Kind, Label, Description, DefaultFor, SHA256, ArchiveURL, ExtractedDir string
	Languages, RequiredFiles                                                   []string
	Engine                                                                     result
	DownloadSizeBytes                                                          int64
}

var speechModels []speechModel

func init() {
	if err := json.Unmarshal(speechCatalog, &speechModels); err != nil {
		panic(err)
	}
}
func localModel(s result, kind string) *speechModel {
	if s["provider"] != "local" {
		return nil
	}
	for i := range speechModels {
		m := &speechModels[i]
		if strings.TrimSuffix(m.Kind, "-offline") != kind {
			continue
		}
		if s["model"] == m.ID || str(s["model"]) == "" && m.DefaultFor == kind {
			return m
		}
	}
	return nil
}
func (a *access) modelPath(m *speechModel) string {
	return filepath.Join(a.home, "models", "local-speech", m.ExtractedDir)
}
func (m *speechModel) installed(dir string) bool {
	if st, e := os.Lstat(dir); e != nil || !st.IsDir() {
		return false
	}
	for _, file := range m.RequiredFiles {
		st, e := os.Lstat(filepath.Join(dir, file))
		if e != nil || !st.IsDir() && (!st.Mode().IsRegular() || st.Size() == 0) {
			return false
		}
	}
	return true
}
func (a *access) modelUsed(m *speechModel) bool {
	features := object(a.clientSettings["features"])
	for _, feature := range []string{"dictation", "voiceMode"} {
		site := object(features[feature])
		if site["enabled"] == true && (localModel(object(site["stt"]), "stt") == m || localModel(object(site["tts"]), "tts") == m) {
			return true
		}
	}
	return false
}

var errSpeechArchive = errors.New("Downloaded model size or SHA-256 does not match the catalog. No model was installed.")

type modelDownload struct {
	verificationFailed bool
	bytes              atomic.Int64
	status             string
}

func (a *access) modelFrame(p *peer, r speechRequest) {
	response := strings.TrimSuffix(r.Type, ".request") + ".response"
	out := result{"requestId": r.RequestID, "error": nil}
	defer p.emit(response, out)
	list := r.Type == "speech.local_models.list.request"
	if list {
		out["models"] = []result{}
	}
	if !a.caller(p).can("daemon.read") || !list && (p.account != "owner" || !a.caller(p).can("daemon.manage")) {
		out["error"] = "Permission denied"
		return
	}
	for i := range speechModels {
		m := &speechModels[i]
		if !list && m.ID != r.ModelID {
			continue
		}
		path := a.modelPath(m)
		downloading := a.speechDownloads[m.ID]
		busy := downloading != nil && downloading.status != "failed"
		if list {
			row := result{"id": m.ID, "label": m.Label, "description": m.Description, "languages": m.Languages, "kind": strings.TrimSuffix(m.Kind, "-offline"), "downloadSizeBytes": m.DownloadSizeBytes, "isDefault": m.DefaultFor != "", "inUse": a.modelUsed(m), "status": "not_installed"}
			if m.installed(path) {
				row["status"] = "installed"
			} else if downloading != nil {
				row["status"], row["receivedBytes"], row["totalBytes"] = downloading.status, downloading.bytes.Load(), m.DownloadSizeBytes
				if !busy {
					row["error"] = "Model download or verification failed"
					if downloading.verificationFailed {
						row["error"] = errSpeechArchive.Error()
					}
				}
			}
			out["models"] = append(out["models"].([]result), row)
			continue
		}
		switch r.Type {
		case "speech.local_models.delete.request":
			if busy || a.modelUsed(m) {
				out["error"] = "Model in use"
				return
			}
			if st, e := os.Lstat(path); e == nil && (!st.IsDir() || !m.installed(path)) {
				out["error"] = "Not a managed model"
				return
			}
			root, e := os.OpenRoot(a.home)
			if e == nil {
				defer root.Close()
				e = root.RemoveAll(filepath.Join("models", "local-speech", m.ExtractedDir))
			}
			if e != nil && !os.IsNotExist(e) {
				out["error"] = "Cannot delete model"
			} else {
				delete(a.speechDownloads, m.ID)
			}
		case "speech.local_models.download.request":
			if busy || m.installed(path) {
				return
			}
			if a.speechDownloads == nil {
				a.speechDownloads = map[string]*modelDownload{}
			}
			d := &modelDownload{status: "downloading"}
			a.speechDownloads[m.ID] = d
			a.sessions.group.Add(1)
			go func() {
				defer a.sessions.group.Done()
				ctx, cancel := context.WithTimeout(a.sessions.ctx, 30*time.Minute)
				defer cancel()
				err := m.install(ctx, path, d, func() { a.mu.Lock(); d.status = "extracting"; a.mu.Unlock() })
				a.mu.Lock()
				defer a.mu.Unlock()
				if err != nil {
					d.status = "failed"
					d.verificationFailed = errors.Is(err, errSpeechArchive)
				} else {
					delete(a.speechDownloads, m.ID)
				}
				for peer := range a.peers {
					a.notifyInfo(peer)
				}
			}()
		default:
			out["error"] = "Unknown model operation"
		}
		return
	}
	if !list {
		out["error"] = "Unknown local model"
	}
}
func (d *modelDownload) Write(b []byte) (int, error) { d.bytes.Add(int64(len(b))); return len(b), nil }
func (m *speechModel) install(ctx context.Context, path string, d *modelDownload, extracting func()) error {
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	tmp, e := os.MkdirTemp(parent, ".install-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	file, e := os.CreateTemp(tmp, "archive-")
	if e != nil {
		return e
	}
	defer file.Close()
	req, e := http.NewRequestWithContext(ctx, "GET", m.ArchiveURL, nil)
	if e != nil {
		return e
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || r.URL.Scheme != "https" || r.URL.Host != "release-assets.githubusercontent.com" {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	res, e := client.Do(req)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return invalid
	}
	if e = m.receiveArchive(file, res.Body, res.ContentLength, d); e != nil {
		return e
	}
	if _, e = file.Seek(0, 0); e != nil {
		return e
	}
	extracting()
	tr := tar.NewReader(bzip2.NewReader(file))
	var total int64
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		name := filepath.FromSlash(h.Name)
		if !filepath.IsLocal(name) || !strings.HasPrefix(filepath.Clean(name)+string(filepath.Separator), m.ExtractedDir+string(filepath.Separator)) {
			return invalid
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		total += h.Size
		if h.Typeflag != tar.TypeReg || total > 4<<30 {
			return invalid
		}
		target := filepath.Join(tmp, name)
		if e = os.MkdirAll(filepath.Dir(target), 0700); e != nil {
			return e
		}
		f, e := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		_, e = io.Copy(f, tr)
		closeErr := f.Close()
		if e != nil {
			return e
		}
		if closeErr != nil {
			return closeErr
		}
	}
	dir := filepath.Join(tmp, m.ExtractedDir)
	if !m.installed(dir) {
		return invalid
	}
	return os.Rename(dir, path)
}

func (m *speechModel) receiveArchive(file io.Writer, body io.Reader, length int64, d *modelDownload) error {
	if length >= 0 && length != m.DownloadSizeBytes {
		return errSpeechArchive
	}
	hash := sha256.New()
	n, e := io.Copy(io.MultiWriter(file, hash, d), io.LimitReader(body, m.DownloadSizeBytes+1))
	if e != nil {
		return e
	}
	if n != m.DownloadSizeBytes || fmt.Sprintf("%x", hash.Sum(nil)) != m.SHA256 {
		return errSpeechArchive
	}
	return nil
}
