package providerinstallation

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
	"strconv"
	"strings"
	"time"
)

func (s *Service) Check(ctx context.Context, id string, refresh bool) (Check, error) {
	launch, key, err := s.resolve(id)
	if err != nil {
		return Check{}, err
	}
	if policies[launch.Kind].check == "" || launch.External {
		return checkStatus("unsupported", ""), nil
	}
	if launch.ChecksDisabled {
		return checkStatus("unknown", "Provider update checks are disabled by the host"), nil
	}
	inspection, err := s.inspectLaunch(ctx, launch, key, refresh)
	if err != nil {
		return Check{}, err
	}
	key += ":" + inspection.Version
	return cachedRead(ctx, s, s.checks, key, refresh, s.options.CheckTimeout, func(check Check) time.Duration {
		if check.Status == "current" || check.Status == "available" {
			return s.options.CheckTTL
		}
		return s.options.InspectTTL
	}, func(ctx context.Context) Check {
		if inspection.Status == "error" {
			return checkStatus("error", inspection.Message)
		}
		if inspection.Status != "installed" {
			return checkStatus("unknown", inspection.Status)
		}
		if launch.Kind == "hoplite" && envValue(launch.Env, "HOPLITE_NO_UPDATE_CHECK") == "1" {
			return checkStatus("unknown", "HOPLITE_NO_UPDATE_CHECK turns update checks off")
		}
		if launch.Kind == "omp" {
			output, err := run(ctx, launch, strings.Fields("update --check"), 8192)
			if err != nil {
				return checkStatus("error", err.Error())
			}
			if strings.Contains(output, "Already up to date") {
				return checkStatus("current", "")
			}
			_, tail, found := strings.Cut(output, "New version available:")
			if found {
				latest := semver.FindString(tail)
				if latest != "" {
					return available(latest)
				}
			}
			return checkStatus("unknown", strings.TrimSpace(output))
		}
		if inspection.Version == "" {
			return checkStatus("unknown", "The configured command does not report its version")
		}
		if launch.Kind == "muse" && !strings.Contains(inspection.Version, "-") {
			return checkStatus("unknown", "This Muse Code does not report its build")
		}
		latest, err := s.options.ReadRelease(ctx, launch)
		if err != nil {
			return checkStatus("error", err.Error())
		}
		if launch.Kind == "muse" {
			if latest == inspection.Version {
				return checkStatus("current", "")
			}
			return available(latest)
		}
		return compare(inspection.Version, latest)
	})
}
func available(v string) Check { return Check{Status: "available", Versions: append([]string(nil), v)} }
func checkStatus(status, message string) Check {
	return Check{Status: status, Message: message, Versions: make([]string, 0)}
}
func compare(installed, latest string) Check {
	left, right := semver.FindString(installed), semver.FindString(latest)
	if left == "" || right == "" {
		return checkStatus("unknown", "Unrecognized release version")
	}
	if left == right {
		return checkStatus("current", "")
	}
	leftNumbers, _, leftPre := strings.Cut(left, "-")
	rightNumbers, _, rightPre := strings.Cut(right, "-")
	a, b := strings.Split(leftNumbers, "."), strings.Split(rightNumbers, ".")
	for i := 0; i < 3; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if y > x {
			return available(latest)
		}
		if y < x {
			return checkStatus("current", "")
		}
	}
	if leftPre && rightPre {
		return checkStatus("unknown", "Cannot compare prereleases")
	}
	if leftPre {
		return available(latest)
	}
	return checkStatus("current", "")
}
func claudeReleaseChannel(launch Launch) string {
	root := envValue(launch.Env, "CLAUDE_CONFIG_DIR")
	if root == "" {
		home := envValue(launch.Env, "HOME")
		if home == "" {
			home = envValue(launch.Env, "USERPROFILE")
		}
		root = filepath.Join(home, ".claude")
	}
	file, err := os.Open(filepath.Join(root, "settings.json"))
	if err != nil {
		return "latest"
	}
	defer file.Close()
	var settings struct {
		Channel string `json:"autoUpdatesChannel"`
	}
	if json.NewDecoder(io.LimitReader(file, 65536)).Decode(&settings) == nil && (settings.Channel == "stable" || settings.Channel == "rc") {
		return settings.Channel
	}
	return "latest"
}

func readRelease(ctx context.Context, launch Launch, client *http.Client) (string, error) {
	executable, err := filepath.EvalSymlinks(launch.Command)
	if err != nil {
		executable = launch.Command
	}
	if launch.Kind == "claude" || launch.Kind == "codex" {
		_, tail, found := strings.Cut(filepath.ToSlash(executable), "/Caskroom/")
		if found {
			cask := strings.Split(tail, "/")[0]
			return releaseField(ctx, client, "https://formulae.brew.sh/api/cask/"+url.PathEscape(cask)+".json", "version")
		}
	}
	switch launch.Kind {
	case "claude":
		channel := launch.ReleaseChannel
		if channel == "" {
			channel = claudeReleaseChannel(launch)
		}
		return releaseText(ctx, client, "https://downloads.claude.ai/claude-code-releases/"+channel)
	case "codex":
		value, err := releaseField(ctx, client, "https://api.github.com/repos/openai/codex/releases/latest", "tag_name")
		var failure *releaseHTTPError
		if errors.As(err, &failure) && failure.throttled {
			value, err = codexReleaseTag(ctx, client)
		}
		return strings.TrimPrefix(value, "rust-v"), err
	case "pi":
		return releaseField(ctx, client, "https://pi.dev/api/latest-version", "version")
	case "hoplite":
		return releaseField(ctx, client, "https://hoplite.sh/downloads/latest.json", "version")
	case "muse":
		channel := envValue(launch.Env, "MUSE_CHANNEL")
		if channel == "" {
			channel = "muse-stable"
		}
		return releaseField(ctx, client, "https://api.meta.ai/muse-code/channels/"+url.PathEscape(channel), "version")
	default:
		return "", fmt.Errorf("provider has no release source")
	}
}
func releaseText(ctx context.Context, client *http.Client, address string) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", "BySpace")
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", &releaseHTTPError{status: response.StatusCode, throttled: response.StatusCode == 429 || (response.StatusCode == 403 && response.Header.Get("X-RateLimit-Remaining") == "0")}
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 65537))
	if len(data) > 65536 {
		return "", fmt.Errorf("release response is too large")
	}
	return strings.TrimSpace(string(data)), err
}

type releaseHTTPError struct {
	status    int
	throttled bool
}

func (e *releaseHTTPError) Error() string {
	return fmt.Sprintf("release source returned HTTP %d", e.status)
}
func codexReleaseTag(ctx context.Context, client *http.Client) (string, error) {
	const page = "https://github.com/openai/codex/releases/latest"
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, page, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", "BySpace")
	redirects := *client
	redirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := redirects.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusFound {
		return "", fmt.Errorf("release page did not redirect to a tag")
	}
	target, err := request.URL.Parse(response.Header.Get("Location"))
	if err != nil {
		return "", err
	}
	const prefix = "/openai/codex/releases/tag/"
	if target.Scheme != "https" || target.Host != "github.com" || !strings.HasPrefix(target.Path, prefix) {
		return "", fmt.Errorf("release page returned an invalid tag location")
	}
	tag := strings.TrimPrefix(target.Path, prefix)
	if tag == "" || strings.Contains(tag, "/") {
		return "", fmt.Errorf("release page returned an invalid tag")
	}
	return tag, nil
}

func releaseField(ctx context.Context, client *http.Client, address, field string) (string, error) {
	text, err := releaseText(ctx, client, address)
	if err != nil {
		return "", err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &fields); err != nil {
		return "", err
	}
	var value string
	if err := json.Unmarshal(fields[field], &value); err != nil {
		return "", fmt.Errorf("release source has no %s", field)
	}
	return value, nil
}
