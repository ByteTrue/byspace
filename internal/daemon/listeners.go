package daemon

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TailscaleNetwork is the tailnet addressing the host currently has. Addresses holds CGNAT
// (100.64.0.0/10) IPv4 addresses that belong to a Tailscale interface; otherAddresses holds the
// same range on another interface, which must not be mistaken for Tailscale.
type TailscaleNetwork struct {
	Addresses      []string
	OtherAddresses map[string]struct{}
}

func isTailnetIPv4(address string) bool {
	ip := net.ParseIP(address)
	if ip == nil || ip.To4() == nil {
		return false
	}
	parts := strings.Split(address, ".")
	if len(parts) != 4 {
		return false
	}
	second, err := strconv.Atoi(parts[1])
	return err == nil && parts[0] == "100" && second >= 64 && second <= 127
}

// InspectTailscaleNetwork reads the host's network interfaces for Tailscale addresses.
func InspectTailscaleNetwork() TailscaleNetwork {
	interfaces, err := net.Interfaces()
	if err != nil {
		return TailscaleNetwork{OtherAddresses: map[string]struct{}{}}
	}
	var all []namedAddress
	for _, iface := range interfaces {
		addresses, addrErr := iface.Addrs()
		if addrErr != nil {
			continue
		}
		for _, addr := range addresses {
			ip := addrIP(addr)
			if ip == "" {
				continue
			}
			all = append(all, namedAddress{name: iface.Name, address: ip})
		}
	}
	return inspectTailscaleFromInterfaces(all)
}

func addrIP(addr net.Addr) string {
	switch value := addr.(type) {
	case *net.IPNet:
		return value.IP.String()
	case *net.IPAddr:
		return value.IP.String()
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err == nil {
		return host
	}
	return strings.TrimSuffix(strings.TrimPrefix(addr.String(), "["), "]")
}

type namedAddress struct {
	name    string
	address string
}

func inspectTailscaleFromInterfaces(addresses []namedAddress) TailscaleNetwork {
	addressesByName := map[string][]string{}
	order := []string{}
	ipv6Tailscale := map[string]bool{}
	for _, entry := range addresses {
		if _, ok := addressesByName[entry.name]; !ok {
			order = append(order, entry.name)
		}
		addressesByName[entry.name] = append(addressesByName[entry.name], entry.address)
		if strings.HasPrefix(strings.ToLower(entry.address), "fd7a:115c:a1e0:") {
			ipv6Tailscale[entry.name] = true
		}
	}
	var tailscaleAddresses []string
	other := map[string]struct{}{}
	for _, name := range order {
		isTailscale := strings.HasPrefix(strings.ToLower(name), "tailscale") || ipv6Tailscale[name]
		for _, address := range addressesByName[name] {
			if !isTailnetIPv4(address) {
				continue
			}
			if isTailscale {
				tailscaleAddresses = append(tailscaleAddresses, address)
			} else {
				other[address] = struct{}{}
			}
		}
	}
	filtered := make([]string, 0, len(tailscaleAddresses))
	for _, address := range tailscaleAddresses {
		if _, conflict := other[address]; !conflict {
			filtered = append(filtered, address)
		}
	}
	return TailscaleNetwork{Addresses: filtered, OtherAddresses: other}
}

// IsTailscaleListener reports whether a saved TCP listener belongs to the Tailscale interface.
func IsTailscaleListener(target ListenTarget, network TailscaleNetwork) bool {
	if target.Kind != "tcp" {
		return false
	}
	if _, other := network.OtherAddresses[target.Host]; other {
		return false
	}
	for _, address := range network.Addresses {
		if address == target.Host {
			return true
		}
	}
	return isTailnetIPv4(target.Host)
}

// SplitListen parses the comma-separated `daemon.listen` value. Sockets and pipes are preserved
// whole because their path may contain a comma.
func SplitListen(listen string) ([]string, error) {
	trimmed := strings.TrimSpace(listen)
	if trimmed == "" {
		return nil, fmt.Errorf("empty listen target")
	}
	if target, err := ParseListenTarget(trimmed); err == nil && target.Kind != "tcp" {
		return []string{trimmed}, nil
	}
	parts := strings.Split(trimmed, ",")
	main := strings.TrimSpace(parts[0])
	if main == "" {
		return nil, fmt.Errorf("invalid listen target: %s", listen)
	}
	out := []string{main}
	seen := map[string]struct{}{main: {}}
	for _, raw := range parts[1:] {
		entry := strings.TrimSpace(raw)
		if _, err := ParseExtraListenAddress(entry); err != nil {
			return nil, err
		}
		if _, ok := seen[entry]; ok {
			continue
		}
		seen[entry] = struct{}{}
		out = append(out, entry)
	}
	return out, nil
}

// ParseExtraListenAddress validates one extra TCP listener address.
func ParseExtraListenAddress(address string) (ListenTarget, error) {
	trimmed := strings.TrimSpace(address)
	if trimmed == "" || strings.Contains(trimmed, ",") {
		return ListenTarget{}, fmt.Errorf("invalid extra TCP listen address: %s", address)
	}
	target, err := ParseListenTarget(trimmed)
	if err != nil || target.Kind != "tcp" || !strings.Contains(trimmed, ":") {
		return ListenTarget{}, fmt.Errorf("invalid extra TCP listen address: %s", address)
	}
	return target, nil
}

// FormatListenTarget formats a parsed target the way daemon.listen stores it.
func FormatListenTarget(target ListenTarget) string {
	if target.Kind == "tcp" {
		host := target.Host
		if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
			host = "[" + host + "]"
		}
		return host + ":" + strconv.Itoa(target.Port)
	}
	return target.Path
}

// ListenerSnapshot is one extra listener's current binding state.
type ListenerSnapshot struct {
	Address string
	State   string // "listening" | "waiting"
}

// ListenerStatus is the daemon-reported listener view for a client endpoint.
type ListenerStatus struct {
	Tailscale      map[string]any
	ExtraListeners []map[string]any
}

func mainTailscaleEndpoint(main ListenTarget, addresses []string) string {
	if main.Kind != "tcp" {
		return ""
	}
	for _, address := range addresses {
		if address == main.Host {
			return FormatListenTarget(main)
		}
	}
	if len(addresses) == 0 {
		return ""
	}
	if main.Host == "0.0.0.0" || main.Host == "::" {
		return net.JoinHostPort(addresses[0], strconv.Itoa(main.Port))
	}
	return ""
}

func tailscaleDescribe(
	listen string,
	main ListenTarget,
	network TailscaleNetwork,
	extras []ListenerSnapshot,
	overridden bool,
) (status map[string]any, configured []ListenerSnapshot) {
	ip := ""
	if len(network.Addresses) > 0 {
		ip = network.Addresses[0]
	}
	for _, extra := range extras {
		target, err := ParseExtraListenAddress(extra.Address)
		if err != nil || main.Kind != "tcp" || !IsTailscaleListener(target, network) {
			continue
		}
		configured = append(configured, extra)
	}
	var current *ListenerSnapshot
	for i := range configured {
		if configured[i].State == "listening" {
			for _, address := range network.Addresses {
				target, _ := ParseExtraListenAddress(configured[i].Address)
				if target.Host == address {
					current = &configured[i]
					break
				}
			}
			if current != nil {
				break
			}
		}
	}
	var shown *ListenerSnapshot
	if current != nil {
		shown = current
	} else if len(configured) > 0 {
		shown = &configured[0]
	}
	mainEndpoint := mainTailscaleEndpoint(main, network.Addresses)
	var address *string
	if mainEndpoint != "" {
		address = &mainEndpoint
	} else if shown != nil {
		target, _ := ParseExtraListenAddress(shown.Address)
		formatted := FormatListenTarget(target)
		address = &formatted
	}
	state := "unavailable"
	if ip != "" {
		state = "off"
	}
	if shown != nil {
		state = "waiting"
		if current != nil {
			state = "on"
		}
	}
	if mainEndpoint != "" {
		state = "on"
	}
	lockedBy := ""
	if mainEndpoint != "" || main.Kind != "tcp" {
		lockedBy = "main"
	}
	if overridden {
		lockedBy = "launch"
	}
	var ipValue any
	if ip != "" {
		ipValue = ip
	}
	status = map[string]any{
		"ip":      ipValue,
		"address": nil,
		"state":   state,
	}
	if address != nil {
		status["address"] = *address
	}
	if lockedBy != "" {
		status["lockedBy"] = lockedBy
	}
	if main.Kind != "tcp" {
		status["mainIsSocket"] = true
	}
	_ = listen
	return status, configured
}

// DescribeListenStatus produces the daemon.get_status tailscale + extraListeners fields.
func DescribeListenStatus(
	listen string,
	main ListenTarget,
	network TailscaleNetwork,
	extras []ListenerSnapshot,
	overridden bool,
	localEndpoint string,
) ListenerStatus {
	status, configured := tailscaleDescribe(listen, main, network, extras, overridden)
	disconnects := false
	if status["lockedBy"] == nil && localEndpoint != "" {
		for _, entry := range configured {
			target, err := ParseExtraListenAddress(entry.Address)
			if err == nil && FormatListenTarget(target) == localEndpoint {
				disconnects = true
				break
			}
		}
	}
	status["disconnectsCurrentConnection"] = disconnects
	extrasOut := make([]map[string]any, 0, len(extras))
	for _, extra := range extras {
		state := extra.State
		if state == "" {
			state = "waiting"
		}
		extrasOut = append(extrasOut, map[string]any{"address": extra.Address, "state": state})
	}
	return ListenerStatus{Tailscale: status, ExtraListeners: extrasOut}
}

// TailscaleChangePlan is what enabling or disabling Tailscale would do to daemon.listen.
type TailscaleChangePlan struct {
	ConfirmationRequired bool
	Listen               string
	DesiredExtras        []string
}

// PlanTailscaleChange validates and computes the config change without touching disk or sockets.
func PlanTailscaleChange(
	startupListen string,
	persisted string,
	main ListenTarget,
	network TailscaleNetwork,
	overridden bool,
	stopped bool,
	extras []ListenerSnapshot,
	localEndpoint string,
	enabled bool,
	confirmed bool,
) (TailscaleChangePlan, error) {
	status, configured := tailscaleDescribe(startupListen, main, network, extras, overridden)
	if stopped || status["lockedBy"] != nil || main.Kind != "tcp" {
		return TailscaleChangePlan{}, fmt.Errorf("Tailscale listen address cannot be changed")
	}
	baseListen := persisted
	if strings.TrimSpace(baseListen) == "" {
		baseListen = startupListen
	}
	parts, err := SplitListen(baseListen)
	if err != nil {
		return TailscaleChangePlan{}, err
	}
	first := parts[0]
	saved := parts[1:]
	live := make([]string, 0, len(extras))
	for _, extra := range extras {
		live = append(live, extra.Address)
	}
	if enabled {
		if len(configured) > 0 {
			return TailscaleChangePlan{ConfirmationRequired: false, Listen: baseListen, DesiredExtras: live}, nil
		}
		if len(network.Addresses) == 0 {
			return TailscaleChangePlan{}, fmt.Errorf("Tailscale is not running")
		}
		if _, err := ParseListenTarget(first); err == nil {
			if target, parseErr := ParseListenTarget(first); parseErr == nil && target.Kind != "tcp" {
				return TailscaleChangePlan{}, fmt.Errorf("The configured main listener is a socket")
			}
		}
		address := net.JoinHostPort(network.Addresses[0], strconv.Itoa(main.Port))
		nextSaved := append([]string{}, saved...)
		found := false
		for _, entry := range nextSaved {
			if target, parseErr := ParseExtraListenAddress(entry); parseErr == nil && FormatListenTarget(target) == address {
				found = true
				break
			}
		}
		if !found {
			nextSaved = append(nextSaved, address)
		}
		liveFound := false
		for _, entry := range live {
			if target, parseErr := ParseExtraListenAddress(entry); parseErr == nil && FormatListenTarget(target) == address {
				liveFound = true
				break
			}
		}
		desired := append([]string{}, live...)
		if !liveFound {
			desired = append(desired, address)
		}
		return TailscaleChangePlan{
			ConfirmationRequired: false,
			Listen:               strings.Join(append([]string{first}, nextSaved...), ","),
			DesiredExtras:        desired,
		}, nil
	}
	if !confirmed && localEndpoint != "" {
		for _, entry := range configured {
			target, parseErr := ParseExtraListenAddress(entry.Address)
			if parseErr == nil && FormatListenTarget(target) == localEndpoint {
				return TailscaleChangePlan{ConfirmationRequired: true}, nil
			}
		}
	}
	removed := map[string]struct{}{}
	for _, entry := range configured {
		removed[entry.Address] = struct{}{}
	}
	remaining := make([]string, 0, len(saved))
	for _, entry := range saved {
		target, parseErr := ParseExtraListenAddress(entry)
		if parseErr == nil && IsTailscaleListener(target, network) {
			continue
		}
		remaining = append(remaining, entry)
	}
	desired := make([]string, 0, len(live))
	for _, entry := range live {
		if _, drop := removed[entry]; drop {
			continue
		}
		desired = append(desired, entry)
	}
	return TailscaleChangePlan{
		ConfirmationRequired: false,
		Listen:               strings.Join(append([]string{first}, remaining...), ","),
		DesiredExtras:        desired,
	}, nil
}

// IsTailscaleEndpoint reports whether a client connected to this local endpoint reached the
// daemon over its Tailscale interface.
func IsTailscaleEndpoint(localEndpoint string, network TailscaleNetwork) bool {
	target, err := ParseListenTarget(strings.TrimSpace(localEndpoint))
	if err != nil || target.Kind != "tcp" {
		return false
	}
	if _, other := network.OtherAddresses[target.Host]; other {
		return false
	}
	for _, address := range network.Addresses {
		if address == target.Host {
			return true
		}
	}
	return false
}

// DaemonListeners owns the extra TCP listeners created from the comma-separated daemon.listen
// value. The main listener stays owned by the daemon process.
type DaemonListeners struct {
	handler       http.Handler
	startupListen string
	overridden    bool
	getMain       func() ListenTarget
	getNetwork    func() TailscaleNetwork
	retryInterval time.Duration
	mu            sync.Mutex
	order         []string
	extras        map[string]*extraListener
	stopped       bool
}

type extraListener struct {
	manager  *DaemonListeners
	address  string
	ctx      context.Context
	cancel   context.CancelFunc
	retryCh  chan struct{}
	mu       sync.Mutex
	state    string
	listener net.Listener
	server   *http.Server
	started  chan struct{}
	done     chan struct{}
}

// NewDaemonListeners builds the extra-listener controller. startupListen is the value the daemon
// was started with; overridden is true when the launch command or environment owns the address.
func NewDaemonListeners(
	handler http.Handler,
	startupListen string,
	overridden bool,
	getMain func() ListenTarget,
	getNetwork func() TailscaleNetwork,
	retryInterval time.Duration,
) *DaemonListeners {
	if getNetwork == nil {
		getNetwork = InspectTailscaleNetwork
	}
	if retryInterval <= 0 {
		retryInterval = 2 * time.Second
	}
	return &DaemonListeners{
		handler:       handler,
		startupListen: startupListen,
		overridden:    overridden,
		getMain:       getMain,
		getNetwork:    getNetwork,
		retryInterval: retryInterval,
		extras:        map[string]*extraListener{},
	}
}

func (m *DaemonListeners) currentMain() ListenTarget {
	if m.getMain != nil {
		target := m.getMain()
		if target.Kind != "" {
			return target
		}
	}
	parts, err := SplitListen(m.startupListen)
	if err != nil {
		return ListenTarget{}
	}
	target, err := ParseListenTarget(parts[0])
	if err != nil {
		return ListenTarget{}
	}
	return target
}

func (m *DaemonListeners) snapshotsLocked() []ListenerSnapshot {
	out := make([]ListenerSnapshot, 0, len(m.order))
	for _, address := range m.order {
		extra := m.extras[address]
		extra.mu.Lock()
		state := extra.state
		extra.mu.Unlock()
		out = append(out, ListenerSnapshot{Address: address, State: state})
	}
	return out
}

func (m *DaemonListeners) snapshots() []ListenerSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotsLocked()
}

// Status reports Tailscale and extra listener state. A local endpoint is the address this client
// reached; turning Tailscale off would disconnect it when that endpoint is a Tailscale listener.
func (m *DaemonListeners) Status(localEndpoint string) ListenerStatus {
	m.mu.Lock()
	stopped := m.stopped
	extras := m.snapshotsLocked()
	m.mu.Unlock()
	network := m.getNetwork()
	status := DescribeListenStatus(
		m.startupListen,
		m.currentMain(),
		network,
		extras,
		m.overridden,
		localEndpoint,
	)
	if stopped {
		status.Tailscale["state"] = "unavailable"
		status.Tailscale["address"] = nil
		status.Tailscale["ip"] = nil
	}
	return status
}

// RefreshStatus retries any waiting listeners and reports fresh status.
func (m *DaemonListeners) RefreshStatus(localEndpoint string) ListenerStatus {
	m.mu.Lock()
	extras := make([]*extraListener, 0, len(m.order))
	for _, address := range m.order {
		extras = append(extras, m.extras[address])
	}
	m.mu.Unlock()
	for _, extra := range extras {
		extra.retry()
	}
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		allListening := true
		for _, extra := range extras {
			extra.mu.Lock()
			state := extra.state
			extra.mu.Unlock()
			if state == "waiting" {
				allListening = false
				break
			}
		}
		if allListening {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return m.Status(localEndpoint)
}

// IsTailscaleEndpoint classifies a local listener endpoint against the current network.
func (m *DaemonListeners) IsTailscaleEndpoint(localEndpoint string) bool {
	return IsTailscaleEndpoint(localEndpoint, m.getNetwork())
}

func (m *DaemonListeners) applyLive(desired []string) {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	wanted := map[string]struct{}{}
	for _, address := range desired {
		wanted[address] = struct{}{}
	}
	var toStop []*extraListener
	var toWait []*extraListener
	for _, address := range append([]string{}, m.order...) {
		if _, keep := wanted[address]; keep {
			continue
		}
		toStop = append(toStop, m.extras[address])
		delete(m.extras, address)
	}
	for _, extra := range toStop {
		extra.close()
	}
	order := make([]string, 0, len(desired))
	for _, address := range desired {
		if _, exists := m.extras[address]; !exists {
			if _, err := ParseExtraListenAddress(address); err != nil {
				continue
			}
			ctx, cancel := context.WithCancel(context.Background())
			extra := &extraListener{
				manager: m, address: address, ctx: ctx, cancel: cancel,
				retryCh: make(chan struct{}, 1), state: "waiting",
				started: make(chan struct{}), done: make(chan struct{}),
			}
			m.extras[address] = extra
			toWait = append(toWait, extra)
			go extra.run()
		}
		order = append(order, address)
	}
	m.order = order
	m.mu.Unlock()
	for _, extra := range toWait {
		<-extra.started
	}
}

// Apply reconciles the live extra listeners with the persisted listen value.
func (m *DaemonListeners) Apply(persisted string) (restartRequired bool, applied bool, err error) {
	effective := m.startupListen
	if !m.overridden && strings.TrimSpace(persisted) != "" {
		effective = persisted
	}
	startupParts, startupErr := SplitListen(m.startupListen)
	parts, partErr := SplitListen(effective)
	if startupErr != nil || partErr != nil {
		return false, false, fmt.Errorf("invalid listen target")
	}
	before := m.snapshots()
	applicable := []string{}
	if m.currentMain().Kind == "tcp" {
		applicable = parts[1:]
	}
	m.applyLive(applicable)
	beforeAddresses := make([]string, 0, len(before))
	for _, entry := range before {
		beforeAddresses = append(beforeAddresses, entry.Address)
	}
	return startupParts[0] != parts[0], strings.Join(beforeAddresses, ",") != strings.Join(applicable, ","), nil
}

// PrepareTailscaleChange computes the change for daemon.tailscale.set.
func (m *DaemonListeners) PrepareTailscaleChange(
	persisted string,
	enabled bool,
	localEndpoint string,
	confirmed bool,
) (TailscaleChangePlan, error) {
	m.mu.Lock()
	stopped := m.stopped
	extras := m.snapshotsLocked()
	m.mu.Unlock()
	return PlanTailscaleChange(
		m.startupListen,
		persisted,
		m.currentMain(),
		m.getNetwork(),
		m.overridden,
		stopped,
		extras,
		localEndpoint,
		enabled,
		confirmed,
	)
}

// ApplyPlan starts or stops the extra listeners the plan calls for.
func (m *DaemonListeners) ApplyPlan(plan TailscaleChangePlan) {
	m.applyLive(plan.DesiredExtras)
}

// Stop closes all extra listeners.
func (m *DaemonListeners) Stop() {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	m.stopped = true
	extras := make([]*extraListener, 0, len(m.extras))
	for _, extra := range m.extras {
		extras = append(extras, extra)
	}
	m.extras = map[string]*extraListener{}
	m.order = nil
	m.mu.Unlock()
	for _, extra := range extras {
		extra.close()
	}
}

func (e *extraListener) retry() {
	select {
	case e.retryCh <- struct{}{}:
	default:
	}
}

func (e *extraListener) close() {
	e.cancel()
	e.mu.Lock()
	ln := e.listener
	server := e.server
	e.listener = nil
	e.server = nil
	e.state = "waiting"
	e.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	if server != nil {
		// Let a response written on the connection that triggered this change flush before its
		// socket is torn down; upstream closes the extra listener's sockets on setImmediate too.
		go func() {
			time.Sleep(10 * time.Millisecond)
			_ = server.Close()
		}()
	}
}

func (e *extraListener) run() {
	defer close(e.done)
	startedOnce := false
	markStarted := func() {
		if !startedOnce {
			startedOnce = true
			close(e.started)
		}
	}
	for {
		if e.ctx.Err() != nil {
			markStarted()
			return
		}
		ln, err := net.Listen("tcp", e.address)
		if err != nil {
			markStarted()
			select {
			case <-e.ctx.Done():
				return
			case <-e.retryCh:
				continue
			case <-time.After(e.manager.retryInterval):
				continue
			}
		}
		server := &http.Server{Handler: e.manager.handler}
		e.mu.Lock()
		e.listener = ln
		e.server = server
		e.state = "listening"
		e.mu.Unlock()
		markStarted()
		serveErr := server.Serve(ln)
		e.mu.Lock()
		if e.server == server {
			e.listener = nil
			e.server = nil
			e.state = "waiting"
		}
		e.mu.Unlock()
		if e.ctx.Err() != nil {
			return
		}
		_ = serveErr
		select {
		case <-e.ctx.Done():
			return
		case <-e.retryCh:
		case <-time.After(e.manager.retryInterval):
		}
	}
}

// StartListeners binds the extra listeners for a daemon at startup without changing config.
func (m *DaemonListeners) StartListeners(persisted string) error {
	_, _, err := m.Apply(persisted)
	return err
}

// Ensure os import is used on platforms where build tags might strip code paths.
var _ = os.Getenv
