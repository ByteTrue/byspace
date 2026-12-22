package providers

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"

	"github.com/ByteTrue/byspace/internal/execres"
)

// AttachedAccountUsageReader never starts or resumes a session. matched is false
// when the existing process cannot establish ownership of this exact launch.
type AttachedAccountUsageReader interface {
	ReadAccountUsage(context.Context, LaunchConfig) (report AccountUsage, matched bool, err error)
}

func museQuotaOwner(cfg LaunchConfig, command string, args []string) string {
	if cfg.Env == nil {
		return ""
	}
	env := make(map[string]string)
	for _, entry := range execres.AppendStandardDirs(cfg.Env) {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		switch key {
		case "BYSPACE_AGENT_ID", "BYSPACE_AGENT_CREDENTIAL":
			continue
		}
		env[key] = value
	}
	encoded, _ := json.Marshal([]any{cfg.Provider, command, execres.LaunchFileIdentities(command, cfg.Cwd, args), args, cfg.Cwd, env})
	return string(encoded)
}

func (s *MuseSession) ReadAccountUsage(ctx context.Context, cfg LaunchConfig) (AccountUsage, bool, error) {
	_, command, argv, err := ProviderCommandForLaunch(cfg)
	if err != nil {
		return AccountUsage{}, false, err
	}
	// Ownership inspection must not probe a replacement command before it is matched.
	if resolved := execres.LookupEnv(command, cfg.Env); resolved != "" {
		command = resolved
	}
	owner := museQuotaOwner(cfg, command, argv[min(1, len(argv)):])
	s.mu.Lock()
	if s.closed || s.status == "closed" || s.conn == nil || owner == "" || owner != s.quotaOwner {
		s.mu.Unlock()
		return AccountUsage{}, false, nil
	}
	conn, quotaID := s.conn, s.quotaID
	s.mu.Unlock()
	raw, err := conn.Request(ctx, "usage/read", map[string]any{})
	s.mu.Lock()
	attached := !s.closed && s.status != "closed" && owner == s.quotaOwner
	s.mu.Unlock()
	if !attached {
		return AccountUsage{}, false, nil
	}
	if err != nil {
		return AccountUsage{AccountID: quotaID}, true, errors.New(museUsageFailureMessage)
	}
	report, err := parseMuseAccountUsage(raw)
	report.AccountID = quotaID
	return report, true, err
}
