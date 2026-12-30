package desktop_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/desktop"
)

func TestDesktopBundle(t *testing.T) {
	handler, err := desktop.Assets()
	if err != nil {
		t.Skip("generate desktop export before exercising embedded assets")
	}
	for _, host := range []string{"wails.localhost", "wails.localhost.invalid"} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest("GET", "http://"+host+"/", nil))
		html := res.Body.String()
		if host != "wails.localhost" {
			if res.Code != 403 {
				t.Fatal("foreign origin served")
			}
			continue
		}
		if !strings.Contains(html, "window.paseoDesktop") || strings.Contains(html, "INITIAL_DAEMON_CONNECTION") || !strings.Contains(html, "/_expo/static/") {
			t.Fatal("invalid desktop bootstrap")
		}
	}
}

func TestWebKitAppOrigin(t *testing.T) {
	handler, err := desktop.Assets()
	if err != nil {
		t.Skip("requires desktop export")
	}
	for _, url := range []string{"wails://localhost/", "http://localhost/", "wails://localhost:1234/", "wails://other/"} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest("GET", url, nil))
		if url == "wails://localhost/" {
			if res.Code != 200 || !strings.Contains(res.Header().Get("Content-Security-Policy"), "frame-src 'none'") {
				t.Fatal(url, res.Code, "missing frame isolation")
			}
		} else if res.Code != 403 {
			t.Fatal("unexpected desktop origin", url)
		}
	}
}
