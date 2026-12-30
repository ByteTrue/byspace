// Package providerinstallation owns provider CLI inspection and explicit native updates.
// It never installs software or derives commands from client input.
package providerinstallation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/providercommand"
)

type Launch struct {
	Kind, Command, Cwd string
	Args, Env          []string
	ChecksDisabled     bool
	External           bool
	ReleaseChannel     string
}
type Inspection struct {
	Status     string `json:"status"`
	Version    string `json:"version"`
	InstallURL string `json:"installUrl"`
	UpdateURL  string `json:"updateUrl"`
	CanUpdate  bool   `json:"canUpdate"`
	Message    string `json:"message"`
}
type Check struct {
	Status   string   `json:"status"`
	Versions []string `json:"versions"`
	Message  string   `json:"message"`
}
type Options struct {
	HTTPClient                   *http.Client
	Resolve                      func(string) (Launch, error)
	ReadRelease                  func(context.Context, Launch) (string, error)
	Now                          func() time.Time
	InspectTTL, CheckTTL         time.Duration
	InspectTimeout, CheckTimeout time.Duration
	OutputLimit                  int
	OnUpdated                    func(string)
}
type cached[T any] struct {
	ready   chan struct{}
	value   T
	expires time.Time
}
type Service struct {
	options     Options
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	closed      bool
	wg          sync.WaitGroup
	inspections map[string]*cached[Inspection]
	checks      map[string]*cached[Check]
	updates     map[string]*runningUpdate
	sequence    uint64
}

func New(options Options) *Service {
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.InspectTTL == 0 {
		options.InspectTTL = 30 * time.Second
	}
	if options.CheckTTL == 0 {
		options.CheckTTL = time.Hour
	}
	if options.InspectTimeout == 0 {
		options.InspectTimeout = 20 * time.Second
	}
	if options.CheckTimeout == 0 {
		options.CheckTimeout = 25 * time.Second
	}
	if options.OutputLimit == 0 {
		options.OutputLimit = 64 * 1024
	}
	if options.ReadRelease == nil {
		client := options.HTTPClient
		if client == nil {
			client = http.DefaultClient
		}
		options.ReadRelease = func(ctx context.Context, launch Launch) (string, error) { return readRelease(ctx, launch, client) }
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{options: options, ctx: ctx, cancel: cancel, inspections: map[string]*cached[Inspection]{}, checks: map[string]*cached[Check]{}, updates: map[string]*runningUpdate{}}
}

// Invalidate removes observations for one saved launcher. In-flight reads
// finish on their detached entries and cannot fill a later caller's cache.
func (s *Service) Invalidate(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.inspections {
		if strings.HasPrefix(key, id+":") {
			delete(s.inspections, key)
		}
	}
	for key := range s.checks {
		if strings.HasPrefix(key, id+":") {
			delete(s.checks, key)
		}
	}
}

func (s *Service) Close() { s.mu.Lock(); s.closed = true; s.cancel(); s.mu.Unlock(); s.wg.Wait() }
func (s *Service) resolve(id string) (Launch, string, error) {
	launch, err := s.options.Resolve(id)
	if err != nil {
		return launch, "", err
	}
	if _, err := providercommand.Parse(append([]string{launch.Command}, launch.Args...)); err != nil {
		return launch, "", fmt.Errorf("providers.%s.%w", id, err)
	}
	launch.External = launch.External || strings.HasPrefix(launch.Command, "http://") || strings.HasPrefix(launch.Command, "https://")
	if launch.Kind == "opencode" && strings.TrimSpace(envValue(launch.Env, "OPENCODE_SERVER_URL")) != "" {
		launch.External = true
	}
	if !launch.External {
		launch.Command = resolveCommand(launch)
		if target, err := filepath.EvalSymlinks(launch.Command); err == nil {
			launch.Command = target
		}
	}
	if launch.Kind == "claude" {
		launch.ReleaseChannel = claudeReleaseChannel(launch)
	}
	stamp := "missing"
	if info, err := os.Stat(launch.Command); err == nil {
		stamp = fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
	}
	return launch, launchIdentity(id, launch) + ":" + stamp, nil
}
func launchIdentity(id string, launch Launch) string {
	// Map iteration may reorder a provider's environment between resolutions.
	// Canonicalize only the identity copy, preserving duplicate-key precedence
	// (and the environment passed to the process) rather than sorting values.
	launch.Env = slices.Clone(launch.Env)
	slices.SortStableFunc(launch.Env, func(left, right string) int {
		leftKey, _, _ := strings.Cut(left, "=")
		rightKey, _, _ := strings.Cut(right, "=")
		if runtime.GOOS == "windows" {
			leftKey, rightKey = strings.ToUpper(leftKey), strings.ToUpper(rightKey)
		}
		return strings.Compare(leftKey, rightKey)
	})
	identity, _ := json.Marshal(launch)
	return id + ":" + string(identity)
}
func resolveCommand(launch Launch) string {
	command := launch.Command
	if strings.ContainsAny(command, `/\`) {
		if !filepath.IsAbs(command) {
			return filepath.Join(launch.Cwd, command)
		}
		return command
	}
	extensions := []string{""}
	if runtime.GOOS == "windows" && filepath.Ext(command) == "" {
		extensions = strings.Split(envValue(launch.Env, "PATHEXT"), ";")
		if len(extensions) == 1 && extensions[0] == "" {
			extensions = []string{".COM", ".EXE", ".BAT", ".CMD"}
		}
	}
	for _, dir := range filepath.SplitList(envValue(launch.Env, "PATH")) {
		if dir == "" {
			continue
		}
		for _, extension := range extensions {
			candidate := filepath.Join(dir, command+extension)
			info, err := os.Stat(candidate)
			if err == nil && !info.IsDir() && (runtime.GOOS == "windows" || info.Mode()&0111 != 0) {
				absolute, err := filepath.Abs(candidate)
				if err == nil {
					return absolute
				}
			}
		}
	}
	// Do not let exec.Cmd fall back to the daemon's different PATH.
	return filepath.Join(launch.Cwd, ".byspace-missing-provider", filepath.Base(command))
}
func envValue(env []string, key string) string {
	// Match os/exec's effective environment: the last duplicate wins, and
	// Windows variable names are case-insensitive.
	for i := len(env) - 1; i >= 0; i-- {
		k, v, ok := strings.Cut(env[i], "=")
		if ok && (k == key || runtime.GOOS == "windows" && strings.EqualFold(k, key)) {
			return v
		}
	}
	return ""
}
func cachedRead[T any](ctx context.Context, s *Service, cache map[string]*cached[T], key string, refresh bool, timeout time.Duration, ttl func(T) time.Duration, run func(context.Context) T) (T, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		var zero T
		return zero, errors.New("provider installations are closed")
	}
	entry := cache[key]
	if entry != nil {
		select {
		case <-entry.ready:
			if refresh || !s.options.Now().Before(entry.expires) {
				entry = nil
			}
		default:
		}
	}
	if entry == nil {
		entry = &cached[T]{ready: make(chan struct{})}
		cache[key] = entry
		s.wg.Add(1)
		go func(entry *cached[T]) {
			defer s.wg.Done()
			runCtx, cancel := context.WithTimeout(s.ctx, timeout)
			defer cancel()
			value := run(runCtx)
			s.mu.Lock()
			entry.value = value
			entry.expires = s.options.Now().Add(ttl(value))
			close(entry.ready)
			s.mu.Unlock()
		}(entry)
	}
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	case <-entry.ready:
		return entry.value, nil
	}
}
func (s *Service) Inspect(ctx context.Context, id string, refresh bool) (Inspection, error) {
	launch, key, err := s.resolve(id)
	if err != nil {
		return Inspection{}, err
	}
	return s.inspectLaunch(ctx, launch, key, refresh)
}
func (s *Service) inspectLaunch(ctx context.Context, launch Launch, key string, refresh bool) (Inspection, error) {
	return cachedRead(ctx, s, s.inspections, key, refresh, s.options.InspectTimeout, func(Inspection) time.Duration { return s.options.InspectTTL }, func(ctx context.Context) Inspection { return inspect(ctx, launch) })
}
func inspect(ctx context.Context, launch Launch) Inspection {
	policy, ok := policies[launch.Kind]
	result := Inspection{Status: "unsupported", InstallURL: policy.install, UpdateURL: policy.update, CanUpdate: len(policy.args) > 0}
	if !ok || launch.External {
		result.CanUpdate = false
		return result
	}
	info, err := os.Stat(launch.Command)
	if err != nil || info.IsDir() {
		result.Status = "not_installed"
		result.CanUpdate = false
		return result
	}
	output, err := run(ctx, launch, []string{"--version"}, 8192)
	if err != nil {
		result.Status = "error"
		result.Message = fmt.Sprintf("Could not read provider version: %v. Check the configured command and environment.", err)
		result.CanUpdate = false
		return result
	}
	result.Status = "installed"
	result.Version = version(launch.Kind, output)
	return result
}
func run(ctx context.Context, launch Launch, args []string, limit int) (string, error) {
	output := &boundedOutput{limit: limit}
	command := command(ctx, launch, args)
	command.Stdout = output
	command.Stderr = output
	err := command.Run()
	return output.String(), err
}
func command(ctx context.Context, launch Launch, args []string) *exec.Cmd {
	prefix := append([]string(nil), launch.Args...)
	if launch.Kind == "omp" {
		prefix = providercommand.OMPCLIArgs(launch.Args)
	}
	if launch.Kind == "agy" || launch.Kind == "hoplite" {
		prefix = providercommand.BeforeSubcommand(prefix, "acp", "--profile")
	}
	cmd := proc.CommandContext(ctx, launch.Command, append(prefix, args...)...)
	cmd.Dir = launch.Cwd
	cmd.Env = launch.Env
	return cmd
}

type boundedOutput struct {
	mu        sync.Mutex
	text      string
	limit     int
	truncated bool
	sanitizer outputSanitizer
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.text += b.sanitizer.append(p)
	var truncated bool
	b.text, truncated = outputTail(b.text, b.limit)
	b.truncated = b.truncated || truncated
	return len(p), nil
}
func (b *boundedOutput) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.text }
