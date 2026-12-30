package desktop

import (
	"embed"
	"errors"
	"io/fs"
	"net/http"
	"runtime"
	"strings"

	"github.com/ByteTrue/byspace/internal/web"
)

//go:generate npm --prefix ../.. run build:app-deps
//go:generate node export.mjs
//go:embed all:bundle
var assets embed.FS

//go:embed preload.js
var preload string

func Assets() (http.Handler, error) {
	files, err := fs.Sub(assets, "bundle/dist")
	if err != nil {
		return nil, err
	}
	html, err := fs.ReadFile(files, "index.html")
	if err != nil {
		return nil, errors.New("Missing desktop Expo export: run go generate ./internal/desktop and rebuild")
	}
	return web.DesktopHandler(files, string(html), strings.Replace(preload, "__BYSPACE_PLATFORM__", runtime.GOOS, 1)), nil
}
