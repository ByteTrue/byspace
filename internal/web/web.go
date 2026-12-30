// Package web serves only the embedded Expo export. Prepare a distributable with
// EXPO_OFFLINE=1 go generate ./internal/web followed by go build ./cmd/byspace.
//
//go:generate npm --prefix ../../packages/app run build:web -- --max-workers 2
//go:generate node prepare.mjs
package web

import (
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// all: is necessary for Expo's _expo chunk tree and .well-known documents.
// The checked-in ignore file lets headless development builds compile without
// frontend tooling. Enabling Web on such a build is a startup error.
//
//go:embed all:bundle
var assets embed.FS

func Handler() (http.Handler, error) {
	files, err := fs.Sub(assets, "bundle/dist")
	if err != nil {
		return nil, err
	}
	index, err := fs.ReadFile(files, "index.html")
	if err != nil || !strings.Contains(string(index), "__BYSPACE_HINT_JSON__") {
		return nil, errors.New("embedded Expo export missing: run go generate ./internal/web and rebuild byspace")
	}
	return &site{files: files, index: string(index)}, nil
}

// DesktopHandler serves a distinct export only to the Wails asset origin.
// Never inject the ordinary browser's initial connection hint into WebView2.
func DesktopHandler(files fs.FS, index, preload string) http.Handler {
	digest := sha256.Sum256([]byte(preload))
	scriptHash := base64.StdEncoding.EncodeToString(digest[:])
	s := &site{files: files, index: strings.Replace(index, "<head>", `<head><script type="module" src="/wails/runtime.js"></script><script>`+preload+"</script>", 1)}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "wails.localhost" && !(r.URL.Scheme == "wails" && r.Host == "localhost" && r.URL.User == nil) {
			http.Error(w, "Forbidden", 403)
			return
		}
		w.Header().Set("Content-Security-Policy", "script-src 'self' 'sha256-"+scriptHash+"' 'wasm-unsafe-eval'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; frame-src 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		s.ServeHTTP(w, r)
	})
}

type site struct {
	files fs.FS
	index string
}

func (s *site) serveIndex(w http.ResponseWriter, r *http.Request) {
	listen := r.Host
	tls := r.URL.Scheme == "https"
	if _, _, err := net.SplitHostPort(listen); err != nil {
		if tls {
			listen += ":443"
		} else {
			listen += ":80"
		}
	}
	// Do not disclose the host's machine name or credentials before sign-in.
	hint, _ := json.Marshal(map[string]any{"listen": listen, "useTls": tls, "label": "BySpace"})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, proxy-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	if r.Method != "HEAD" {
		io.WriteString(w, strings.Replace(s.index, "__BYSPACE_HINT_JSON__", string(hint), 1))
	}
}

func exists(files fs.FS, name string) bool {
	info, err := fs.Stat(files, name)
	return err == nil && info.Mode().IsRegular()
}

var hashed = regexp.MustCompile("(?i)[-.][0-9a-f]{16,}[-.]")
var types = map[string]string{
	".js": "application/javascript; charset=utf-8", ".mjs": "application/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".json": "application/json; charset=utf-8", ".wasm": "application/wasm", ".ttf": "font/ttf", ".woff2": "font/woff2", ".woff": "font/woff",
}

func (s *site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		http.NotFound(w, r)
		return
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	prefix, _, _ := strings.Cut(name, "/")
	switch prefix {
	case "api", "mcp", "_internal", "public", "ws":
		http.NotFound(w, r)
		return
	}
	if name == "" || name == "index.html" {
		s.serveIndex(w, r)
		return
	}
	raw, gz, br := exists(s.files, name), exists(s.files, name+".gz"), exists(s.files, name+".br")
	if !raw && !gz {
		if prefix == ".well-known" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(404)
			io.WriteString(w, `{"error":"Not found"}`)
			return
		}
		s.serveIndex(w, r)
		return
	}
	w.Header().Add("Vary", "Accept-Encoding")
	encoding := negotiate(r.Header.Get("Accept-Encoding"), br, gz)
	if encoding == "" {
		w.WriteHeader(http.StatusNotAcceptable)
		return
	}
	file := name
	switch encoding {
	case "br":
		file += ".br"
	case "gzip":
		file += ".gz"
	case "identity":
		if !raw {
			file += ".gz"
		}
	}
	source, err := s.files.Open(file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer source.Close()
	var body io.Reader = source
	if encoding != "identity" {
		w.Header().Set("Content-Encoding", encoding)
	} else if !raw {
		reader, err := gzip.NewReader(source)
		if err != nil {
			http.Error(w, "Unreadable asset", 500)
			return
		}
		defer reader.Close()
		body = reader
	}
	ext := strings.ToLower(path.Ext(name))
	mimeType := types[ext]
	if mimeType == "" {
		mimeType = mime.TypeByExtension(ext)
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mimeType)
	if hashed.MatchString(path.Base(name)) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	if r.Method != "HEAD" {
		io.Copy(w, body)
	}
}

func negotiate(header string, br, gz bool) string {
	weights := map[string]float64{}
	for _, item := range strings.Split(strings.ToLower(header), ",") {
		name, param, ok := strings.Cut(strings.TrimSpace(item), ";")
		weight := 1.0
		if ok {
			weight, _ = strconv.ParseFloat(strings.TrimPrefix(strings.TrimSpace(param), "q="), 64)
		}
		weights[name] = weight
	}
	var selected string
	highest := 0.0
	for _, encoding := range []string{"br", "gzip", "identity"} {
		if encoding == "br" && !br || encoding == "gzip" && !gz {
			continue
		}
		weight, ok := weights[encoding]
		if !ok {
			weight, ok = weights["*"]
		}
		if !ok && encoding == "identity" && selected == "" {
			return encoding
		}
		if weight > highest {
			highest = weight
			selected = encoding
		}
	}
	return selected
}
