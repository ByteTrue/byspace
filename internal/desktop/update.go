package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Set only by a BySpace release build. Neither application messages nor
// inherited Paseo configuration may supply an update origin or an installer.
var UpdateOrigin string

type release struct {
	Product string `json:"product"`
	Channel string `json:"channel"`
	Version string `json:"version"`
	Body    string `json:"body"`
	Date    string `json:"date"`
}

type updateState struct {
	Version *string `json:"targetVersion"`
	Error   *string `json:"targetVersionError"`
}

func checkRelease(ctx context.Context, channel string) (release, error) {
	var r release
	source, err := url.Parse(UpdateOrigin)
	if err != nil || source.Scheme != "https" || source.Hostname() == "" || source.User != nil || source.RawQuery != "" || source.Fragment != "" {
		return r, errors.New("BySpace update source is not configured")
	}
	endpoint := source.JoinPath(channel, "windows", runtime.GOARCH, "latest.json")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return r, err
	}
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return r, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return r, fmt.Errorf("BySpace update source returned %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&r); err != nil {
		return r, err
	}
	if r.Product != "BySpace" || r.Channel != channel || r.Version == "" {
		return r, errors.New("Invalid BySpace update metadata")
	}
	return r, nil
}

func (h *Host) updates(ctx context.Context, command string, args json.RawMessage) (fields, error) {
	path := filepath.Join(h.home, "desktop-update.json")
	var state updateState
	if command == "desktop_update_diagnostics" {
		b, err := os.ReadFile(path)
		if err == nil {
			if err = json.Unmarshal(b, &state); err != nil {
				return nil, err
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		return fields{"platform": "win32", "currentVersion": Version, "targetVersion": state.Version, "targetVersionError": state.Error}, nil
	}
	if command == "install_app_update" || command == "run_local_daemon_update" {
		const msg = "No verified BySpace update is staged"
		return fields{"installed": false, "errorMessage": msg, "exitCode": 1, "stderr": msg}, nil
	}
	var request struct{ Intent, ReleaseChannel string }
	if err := json.Unmarshal(args, &request); err != nil {
		return nil, err
	}
	if request.ReleaseChannel != "stable" && request.ReleaseChannel != "nightly" {
		return nil, errors.New("Invalid release channel")
	}
	response := fields{"currentVersion": Version, "hasUpdate": false, "downloading": false, "readyToInstall": false}
	if request.Intent == "automatic" && (h.settings.Updates.Mode == "off" || UpdateOrigin == "") {
		return response, nil
	}
	r, err := checkRelease(ctx, request.ReleaseChannel)
	if err != nil {
		msg := err.Error()
		state.Error = &msg
		response["errorMessage"] = msg
	} else {
		state.Version = &r.Version
		response["latestVersion"] = r.Version
		response["date"] = r.Date
		response["body"] = r.Body
		if r.Version != Version {
			response["errorMessage"] = "No verified BySpace update is staged"
		}
	}
	return response, save(h.home, "desktop-update.json", state)
}
