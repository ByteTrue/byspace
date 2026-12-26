package providers

import (
	"encoding/json"
	"math"
	"strings"
	"time"
)

// Native runtime defaults for the controls that are resolved at the provider boundary.
// These match the pinned adapters: Pi defaults both its RPC and extension-result waits,
// while OMP uses its configured RPC timeout for ready and negotiation when one is set.
const (
	defaultPiRPCTimeoutMs       = 60000
	defaultPiExtensionTimeoutMs = 30000
	defaultOMPReadyTimeoutMs    = 20000
	defaultOMPRPCTimeoutMs      = 60000
)

type piRuntimeOptions struct {
	sessionDir       string
	rpcTimeout       time.Duration
	extensionTimeout time.Duration
}

type ompRuntimeOptions struct {
	sessionDir   string
	readyTimeout time.Duration
	rpcTimeout   time.Duration
}

// resolvePiRuntimeOptions reads the disposable effective option view. Nil means the native
// default rather than an omitted control, so a reset cannot leave a stale adapter value.
func validatePiProviderOptions(spec ProviderSpec, options map[string]any) error {
	_, err := resolvePiRuntimeOptions(spec.ID, options)
	return err
}

func validateOMPProviderOptions(spec ProviderSpec, options map[string]any) error {
	if _, err := resolveOMPRuntimeOptions(spec.ID, options); err != nil {
		return err
	}
	for _, key := range []string{"smolModel", "slowModel", "planModel"} {
		if value := options[key]; value != nil {
			text, ok := value.(string)
			if !ok || strings.TrimSpace(text) == "" {
				return invalidProviderOption(spec.ID, key, "a nonblank string")
			}
		}
	}
	if value := options["fast_mode"]; value != nil {
		if _, ok := value.(bool); !ok {
			return invalidProviderOption(spec.ID, "fast_mode", "a boolean")
		}
	}
	return nil
}

func resolvePiRuntimeOptions(provider string, options map[string]any) (piRuntimeOptions, error) {
	sessionDir, _, err := sessionDirOption(provider, options)
	if err != nil {
		return piRuntimeOptions{}, err
	}
	rpcMillis, rpcSet, err := timeoutMillisOption(provider, "rpcTimeoutMs", options["rpcTimeoutMs"])
	if err != nil {
		return piRuntimeOptions{}, err
	}
	extensionMillis, extensionSet, err := timeoutMillisOption(provider, "extensionTimeoutMs", options["extensionTimeoutMs"])
	if err != nil {
		return piRuntimeOptions{}, err
	}
	if !rpcSet {
		rpcMillis = defaultPiRPCTimeoutMs
	}
	if !extensionSet {
		extensionMillis = defaultPiExtensionTimeoutMs
	}
	return piRuntimeOptions{
		sessionDir:       sessionDir,
		rpcTimeout:       time.Duration(rpcMillis) * time.Millisecond,
		extensionTimeout: time.Duration(extensionMillis) * time.Millisecond,
	}, nil
}

// resolveOMPRuntimeOptions applies the native OMP rule: a configured rpcTimeoutMs overrides
// both the ready wait and every request deadline; omission keeps the 20s/60s defaults.
func resolveOMPRuntimeOptions(provider string, options map[string]any) (ompRuntimeOptions, error) {
	sessionDir, _, err := sessionDirOption(provider, options)
	if err != nil {
		return ompRuntimeOptions{}, err
	}
	rpcMillis, rpcSet, err := timeoutMillisOption(provider, "rpcTimeoutMs", options["rpcTimeoutMs"])
	if err != nil {
		return ompRuntimeOptions{}, err
	}
	if !rpcSet {
		return ompRuntimeOptions{
			sessionDir:   sessionDir,
			readyTimeout: defaultOMPReadyTimeoutMs * time.Millisecond,
			rpcTimeout:   defaultOMPRPCTimeoutMs * time.Millisecond,
		}, nil
	}
	configured := time.Duration(rpcMillis) * time.Millisecond
	return ompRuntimeOptions{sessionDir: sessionDir, readyTimeout: configured, rpcTimeout: configured}, nil
}

// sessionDirOption validates an explicit session directory override. A present nil is a reset
// to the adapter's native discovery; an empty or non-string value is invalid.
func sessionDirOption(provider string, options map[string]any) (string, bool, error) {
	raw, present := options["sessionDir"]
	if !present {
		return "", false, nil
	}
	if raw == nil {
		return "", true, nil
	}
	value, ok := raw.(string)
	if !ok || strings.TrimSpace(value) == "" || strings.ContainsRune(value, 0) {
		return "", true, invalidProviderOption(provider, "sessionDir", "a nonblank string")
	}
	return strings.TrimSpace(value), true, nil
}

// timeoutMillisOption validates positive integral millisecond timeouts. Nil is an explicit reset.
func timeoutMillisOption(provider, key string, raw any) (int64, bool, error) {
	if raw == nil {
		return 0, false, nil
	}
	var millis float64
	switch value := raw.(type) {
	case int:
		millis = float64(value)
	case int8:
		millis = float64(value)
	case int16:
		millis = float64(value)
	case int32:
		millis = float64(value)
	case int64:
		millis = float64(value)
	case uint:
		millis = float64(value)
	case uint8:
		millis = float64(value)
	case uint16:
		millis = float64(value)
	case uint32:
		millis = float64(value)
	case uint64:
		millis = float64(value)
	case float32:
		millis = float64(value)
	case float64:
		millis = value
	case json.Number:
		parsed, err := value.Float64()
		if err != nil {
			return 0, true, invalidProviderOption(provider, key, "a positive integer")
		}
		millis = parsed
	default:
		return 0, true, invalidProviderOption(provider, key, "a positive integer")
	}
	maxMillis := float64(math.MaxInt64 / int64(time.Millisecond))
	if math.IsNaN(millis) || math.IsInf(millis, 0) || millis <= 0 || math.Trunc(millis) != millis || millis > maxMillis {
		return 0, true, invalidProviderOption(provider, key, "a positive integer")
	}
	return int64(millis), true, nil
}
