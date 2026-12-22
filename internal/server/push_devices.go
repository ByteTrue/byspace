package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/push"
)

const pushLease = 48 * time.Hour

type pushPreferences struct {
	Enabled      bool            `json:"enabled"`
	HidePreviews *bool           `json:"hidePreviews"`
	Events       map[string]bool `json:"events"`
}

type pushDevice struct {
	Token       string          `json:"token"`
	Preferences pushPreferences `json:"preferences"`
	Locale      string          `json:"locale"`
	ExpiresAt   time.Time       `json:"expiresAt"`
}

type pushRegistry struct {
	mu sync.Mutex
	// If the disk write fails, don't continue sending with the old privacy policy.
	suspended map[string]bool
	latest    map[string]time.Time
}

// Legacy strings carry neither consent for an event nor a lease. The browser
// renews its existing subscription with its saved preferences on reconnect.
func (s *Server) readPushDevicesLocked(now time.Time) (map[string]pushDevice, error) {
	devices := make(map[string]pushDevice)
	raw, err := os.ReadFile(filepath.Join(s.homeDir, "push-tokens.json"))
	if errors.Is(err, os.ErrNotExist) {
		return devices, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	for _, entry := range entries {
		var device pushDevice
		if json.Unmarshal(entry, &device) != nil || !device.ExpiresAt.After(now) || device.Preferences.HidePreviews == nil {
			continue
		}
		if sub, err := push.ParseSubscription(device.Token); err == nil {
			devices[sub.Endpoint] = device
		}
	}
	return devices, nil
}

func (s *Server) pushDevices(now time.Time) map[string]pushDevice {
	registry := &s.pushRegistry
	registry.mu.Lock()
	defer registry.mu.Unlock()
	devices, _ := s.readPushDevicesLocked(now)
	for endpoint := range registry.suspended {
		delete(devices, endpoint)
	}
	return devices
}

// Serialize read/modify/write, never the HTTP request. A late 410 or revocation
// for an old token must not discard a replacement at the same endpoint.
func (s *Server) updatePushDevice(device pushDevice, remove bool) error {
	sub, err := push.ParseSubscription(device.Token)
	if err != nil {
		return errors.New("invalid Web Push subscription")
	}
	registry := &s.pushRegistry
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if registry.suspended == nil {
		registry.suspended = make(map[string]bool)
	}
	now := time.Now().UTC()
	devices, err := s.readPushDevicesLocked(now)
	if err != nil {
		registry.suspended[sub.Endpoint] = true
		return err
	}
	if remove {
		old, ok := devices[sub.Endpoint]
		if !ok || old.Token != device.Token || (!device.ExpiresAt.IsZero() && !device.ExpiresAt.Equal(old.ExpiresAt)) {
			return nil
		}
		delete(devices, sub.Endpoint)
	} else {
		if device.Preferences.HidePreviews == nil || device.Preferences.Events == nil || (device.Locale != "en" && device.Locale != "zh-CN") {
			registry.suspended[sub.Endpoint] = true
			return errors.New("invalid notification preferences")
		}
		device.ExpiresAt = now.Add(pushLease)
		devices[sub.Endpoint] = device
	}
	entries := make([]pushDevice, 0, len(devices))
	for _, device := range devices {
		entries = append(entries, device)
	}
	slices.SortFunc(entries, func(a, b pushDevice) int { return strings.Compare(a.Token, b.Token) })
	raw, err := json.Marshal(entries)
	if err == nil {
		err = home.WriteAtomic(filepath.Join(s.homeDir, "push-tokens.json"), append(raw, '\n'), 0600)
	}
	if err != nil {
		registry.suspended[sub.Endpoint] = true
		return err
	}
	delete(registry.suspended, sub.Endpoint)
	return nil
}

func (s *Server) handlePushSubscription(ctx context.Context, sink frameSink, raw json.RawMessage, remove bool) {
	var req struct {
		RequestID   string          `json:"requestId"`
		Token       string          `json:"token"`
		Preferences pushPreferences `json:"preferences"`
		Locale      string          `json:"locale"`
	}
	err := json.Unmarshal(raw, &req)
	if err == nil {
		err = s.updatePushDevice(pushDevice{Token: req.Token, Preferences: req.Preferences, Locale: req.Locale}, remove)
	}
	var failure *string
	if err != nil {
		message := "Could not save Web Push subscription"
		failure = &message
	}
	if remove {
		_ = s.sendSessionMsg(ctx, sink, "push.unregister.response", map[string]any{"requestId": req.RequestID, "error": failure})
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "push.register.response", map[string]any{"requestId": req.RequestID, "error": failure})
}
