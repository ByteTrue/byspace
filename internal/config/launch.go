package config

import (
	"fmt"
	"os"
	"slices"
	"strings"
)

func Split(value string) []string {
	out := []string{}
	for _, item := range strings.Split(value, ",") {
		if v := strings.TrimSpace(item); v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func boolean(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "yes", "true", "on":
		return true, true
	case "0", "no", "false", "off":
		return false, true
	}
	return false, false
}

func Load(home string, deployment bool) (*Live, error) {
	d, err := Read(home)
	if err != nil {
		return nil, err
	}
	if err := d.runnable(); err != nil {
		return nil, err
	}
	o := map[string]any{}
	l := &Live{Home: home, Startup: d, Current: d, Overrides: o}
	if !deployment {
		return l, nil
	}
	// Image defaults are weaker than both saved settings and deployment overrides.
	l.webDefault, _ = boolean(os.Getenv("BYSPACE_CONTAINER"))
	if address, ok := os.LookupEnv("BYSPACE_LISTEN"); ok {
		o["daemon.listen"] = address
	} else if _, ok := d.Get("daemon.listen"); !ok && os.Getenv("PORT") != "" {
		o["daemon.listen"] = "127.0.0.1:" + os.Getenv("PORT")
	}
	for env, key := range map[string]string{"WEB_UI_ENABLED": "features.webUi.enabled", "RELAY_ENABLED": "daemon.relay.enabled", "RELAY_USE_TLS": "daemon.relay.useTls", "RELAY_PUBLIC_USE_TLS": "daemon.relay.publicUseTls"} {
		if v, ok := boolean(os.Getenv("BYSPACE_" + env)); ok {
			o[key] = v
		}
	}
	for env, key := range map[string]string{"RELAY_ENDPOINT": "daemon.relay.endpoint", "RELAY_PUBLIC_ENDPOINT": "daemon.relay.publicEndpoint", "WEB_UI_DIST_DIR": "features.webUi.distDir"} {
		if v := strings.TrimSpace(os.Getenv("BYSPACE_" + env)); v != "" {
			o[key] = v
		}
	}
	hosts, ok := os.LookupEnv("BYSPACE_HOSTNAMES")
	if !ok {
		hosts = os.Getenv("BYSPACE_ALLOWED_HOSTS")
	}
	l.allHosts = strings.EqualFold(strings.TrimSpace(hosts), "true")
	l.hosts = Split(hosts)
	l.origins = Split(os.Getenv("BYSPACE_CORS_ORIGINS"))
	if v := strings.TrimSpace(os.Getenv("BYSPACE_TRUSTED_PROXIES")); v != "" {
		if b, ok := boolean(v); ok {
			if b {
				o["daemon.trustedProxies"] = true
			} else {
				o["daemon.trustedProxies"] = []string{}
			}
		} else {
			o["daemon.trustedProxies"] = Split(v)
		}
	}
	if _, err := listeners(l.Listen()); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *Live) Listen() string {
	if v, ok := l.Overrides["daemon.listen"]; ok {
		return v.(string)
	}
	return l.Startup.Listen()
}

func (l *Live) Addresses() []string {
	if v, ok := l.Overrides["daemon.listen"]; ok {
		addresses, _ := listeners(v.(string))
		return addresses
	}
	addresses, _ := listeners(l.Current.Listen())
	return addresses
}

func (l *Live) WebEnabled() bool {
	if v, ok := l.Overrides["features.webUi.enabled"]; ok {
		return v == true
	}
	v, set := l.Startup.Get("features.webUi.enabled")
	if !set {
		return l.webDefault
	}
	return v == true
}

type Policy struct {
	Hosts, Origins, Proxies []string
	AllHosts, AllProxies    bool
}

func values(raw any, extra []string) []string {
	out := []string{}
	if v, ok := raw.([]string); ok {
		out = append(out, v...)
	}
	if v, ok := raw.([]any); ok {
		for _, s := range v {
			out = append(out, fmt.Sprint(s))
		}
	}
	for _, v := range extra {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func (l *Live) Policy() Policy {
	hosts, ok := l.Value("daemon.hostnames")
	if !ok {
		hosts, _ = l.Value("daemon.allowedHosts")
	}
	origins, _ := l.Value("daemon.cors.allowedOrigins")
	proxies, ok := l.Value("daemon.trustedProxies")
	if !ok {
		proxies = []string{"loopback"}
	}
	return Policy{Hosts: values(hosts, l.hosts), AllHosts: hosts == true || l.allHosts, Origins: values(origins, l.origins), Proxies: values(proxies, nil), AllProxies: proxies == true}
}
