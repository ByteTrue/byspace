package server

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/agent/title"
	"github.com/ByteTrue/byspace/internal/attachment"
	"github.com/ByteTrue/byspace/internal/attention"
	"github.com/ByteTrue/byspace/internal/authz"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/e2ee"
	"github.com/ByteTrue/byspace/internal/gitdiff"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/naming"
	"github.com/ByteTrue/byspace/internal/providerinstallation"
	"github.com/ByteTrue/byspace/internal/schedule"
	"github.com/ByteTrue/byspace/internal/server/idlecleanup"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/ByteTrue/byspace/internal/webui"
	"github.com/ByteTrue/byspace/internal/workspace"
	"github.com/ByteTrue/byspace/internal/workspace/directorysync"
	"github.com/ByteTrue/byspace/internal/workspace/projecticon"
)

const WSProtocolVersion = 1

// WebSocket close codes, matching archive/.../websocket-server.ts so a client that
// distinguishes "took too long to say hello" from "version mismatch" keeps working.
const (
	wsCloseHelloTimeout      = 4001
	wsCloseInvalidHello      = 4002
	wsCloseIncompatibleProto = 4003
	wsCloseServerShutdown    = 1001
	// A relay connection that never proves a password, or proves the wrong one. Distinct from the
	// hello timeout so a client can tell "set or enter the password" from "the socket stalled".
	wsCloseRelayAuthRequired = 4004
	wsHelloTimeout           = 15 * time.Second
)

// Options configures the Go BySpace daemon server.
type Options struct {
	HomeDir      string
	Version      string
	WebUI        *webui.Handler
	PiCommand    string
	PiSessionDir string
	// ListenAddr is the address the daemon bound to; agents learn it as BYSPACE_HOST.
	ListenAddr string
	// RelayUseTLS marks the startup override relay as wss://. Set from --relay-use-tls.
	RelayUseTLS bool
	// RelayOverride is a --relay launch override: one endpoint that replaces the persisted
	// endpoint set for this launch without rewriting config.json.
	RelayOverride string
	// ChiefIdleSweepInterval overrides how often the server looks for Chief sessions that have gone
	// idle. Zero keeps the one-minute default the chief bridge carries.
	ChiefIdleSweepInterval time.Duration
	// UpdateClock is the clock the daemon's own update cadence reads: the periodic check and the
	// idle watcher that hands a pending restart to the process owner. Nil uses the wall clock.
	UpdateClock func() time.Time
	// UpdateWatchInterval overrides how often that cadence wakes. Zero keeps the five-second default.
	UpdateWatchInterval time.Duration
	// UpdateExecutable is the binary an install replaces. Empty resolves the one this process runs
	// from, which is what a daemon always uses; a fixture that must not overwrite the binary it is
	// running from names a file of its own.
	UpdateExecutable string
	// UsageTransport is the explicit HTTP transport port for authorized usage integrations.
	// Nil uses the restricted production transport, never the process-global client.
	UsageTransport http.RoundTripper
	// SkipProviderCatalogWarmup disables background provider catalog warmup.
	SkipProviderCatalogWarmup bool
	// GetTailscaleNetwork overrides Tailscale interface inspection in tests and embedded servers.
	GetTailscaleNetwork func() daemon.TailscaleNetwork
}

type managedPi struct {
	// recordMu guards record. Read it through recordSnapshot and write it through mutateRecord or
	// replaceRecord; nothing else touches the field.
	recordMu        sync.Mutex
	chiefDispatchMu sync.Mutex // orders daemon prompts and checkpoint delivery for this Chief session
	permissionMu    sync.Mutex // Serialize the pending check and response across clients.
	record          store.AgentRecord
	session         providers.ManagedSession
	transition      atomic.Pointer[turnTransition]
	// usageMu guards usageStop. A turn can end from several goroutines at once — the provider's
	// event stream reports process_exit while the prompt call returns its own error — and each of
	// them stops the sampler, so an unguarded hand-off panics with "close of closed channel".
	// Start it through startUsagePolling and read it through usagePollingActive; only
	// stopUsagePolling closes it. A test seeds the field directly to pin a running sampler.
	usageMu sync.Mutex
	// usageStop closes the in-flight usage sampler for this turn.
	usageStop       chan struct{}
	turnSeq         int64
	chiefPending    *chiefTurnConfirmation // guarded by Server.mu; one per serialized dispatch
	handoffPending  *chiefTurnConfirmation // guarded by Server.mu; native admission for the pending handoff
	handoffInFlight bool                   // guarded by Server.mu; prompt carrying handoffPending has not returned
	runtimeID       string
	turns           recentTurns
	// admittedPrompts counts prompts the daemon has admitted and not yet handed off to the
	// provider. While it is non-zero the runtime is not idle and must not be collected.
	admittedPrompts int
	settlingTurns   int          // guarded by Server.mu until Chief has consumed the terminal event
	review          *chiefReview // guarded by Server.mu from inbox admission through delivery
	// closing marks a session the daemon is closing on purpose. A provider reports process_exit from
	// cmd.Wait even when the daemon is the one that killed it, so without this flag every deliberate
	// close (restart, unload, archive, harness switch, shutdown) is indistinguishable from a crash.
	closing atomic.Bool
	// sessionBaseline remembers the Pi session file the runtime last loaded or finished writing.
	// A different size/mtime while the runtime is idle means another Pi process (a terminal)
	// appended to the same session; the runtime must reload from disk before it is used again.
	sessionBaselineMu      sync.Mutex
	sessionBaselinePath    string
	sessionBaselineSize    int64
	sessionBaselineModTime time.Time
	subagentsMu            sync.Mutex
	publishedSubagents     map[string]subagentWireKey
}

type optionalWireString struct {
	set   bool
	value string
}

func makeOptionalWireString(p *string) optionalWireString {
	if p == nil {
		return optionalWireString{}
	}
	return optionalWireString{set: true, value: *p}
}

// subagentWireKey mirrors the JSON-serialized fields of sdk.SubagentDescriptor so dedup compares
// exact wire state without marshaling JSON or depending on json:"-" internal fields.
type subagentWireKey struct {
	id               string
	parentAgentID    string
	parentSubagentID optionalWireString
	provider         string
	title            optionalWireString
	description      optionalWireString
	status           string
	createdAt        string
	updatedAt        string
	toolCallID       optionalWireString
	cwd              optionalWireString
	subtitle         optionalWireString
}

func wireKeyForSubagent(sub sdk.SubagentDescriptor) subagentWireKey {
	return subagentWireKey{
		id:               sub.ID,
		parentAgentID:    sub.ParentAgentID,
		parentSubagentID: makeOptionalWireString(sub.ParentSubagentID),
		provider:         sub.Provider,
		title:            makeOptionalWireString(sub.Title),
		description:      makeOptionalWireString(sub.Description),
		status:           sub.Status,
		createdAt:        sub.CreatedAt,
		updatedAt:        sub.UpdatedAt,
		toolCallID:       makeOptionalWireString(sub.ToolCallID),
		cwd:              makeOptionalWireString(sub.Cwd),
		subtitle:         makeOptionalWireString(sub.Subtitle),
	}
}

func (mp *managedPi) clearPublishedSubagents() {
	mp.subagentsMu.Lock()
	mp.publishedSubagents = nil
	mp.subagentsMu.Unlock()
}

func (s *Server) publishSubagents(mp *managedPi, parentAgentID string, subs []sdk.SubagentDescriptor) {
	for _, sub := range subs {
		s.publishSubagent(mp, parentAgentID, sub)
	}
}

func (s *Server) publishSubagent(mp *managedPi, parentAgentID string, sub sdk.SubagentDescriptor) {
	if sub.ParentAgentID == "" {
		sub.ParentAgentID = parentAgentID
	}
	key := wireKeyForSubagent(sub)
	// Hold subagentsMu across the broadcast so two concurrent updates for the same subagent cannot
	// overwrite clients out of order while leaving the newer key cached.
	mp.subagentsMu.Lock()
	defer mp.subagentsMu.Unlock()
	if mp.publishedSubagents == nil {
		mp.publishedSubagents = make(map[string]subagentWireKey)
	}
	if mp.publishedSubagents[sub.ID] == key {
		return
	}
	mp.publishedSubagents[sub.ID] = key
	s.broadcastSessionMsg("agent.provider_subagents.update", map[string]any{
		"kind":     "upsert",
		"subagent": sub,
	})
}

// closeSession closes the provider session and records that the close was deliberate, so the
// process_exit the provider reports afterwards is not mistaken for a failed turn.
func (mp *managedPi) closeSession() error {
	if mp == nil || mp.session == nil {
		return nil
	}
	mp.closing.Store(true)
	mp.turns.endRuntime(turnUnknown, "")
	return mp.session.Close()
}

type downloadTokenEntry struct {
	absPath   string
	fileName  string
	mimeType  string
	size      int64
	expiresAt time.Time
}

type frameSink interface {
	SendText(ctx context.Context, text string) error
	SendBinary(ctx context.Context, data []byte) error
	Close(code websocket.StatusCode, reason string) error
}

type wsSink struct {
	ws      *websocket.Conn
	writeMu sync.Mutex
	// pending is bytes handed to the connection but not yet flushed — Go's equivalent of the
	// JavaScript `socket.bufferedAmount` the Node daemon used to decide when a slow client should
	// get a snapshot instead of more output.
	pending atomic.Int64
}

// Buffered reports bytes queued for this connection.
func (w *wsSink) Buffered() int64 { return w.pending.Load() }

// bufferedReporter is implemented by sinks that can report their write backlog. Sinks without it
// (test doubles, adapters over another transport) report 0, which disables the backpressure gate
// rather than failing it.
type bufferedReporter interface{ Buffered() int64 }

// sinkBuffered reports how much output a sink still owes the network, and whether the sink can
// report it at all.
//
// The second return is the difference between "nothing is queued" and "this transport has no
// backpressure signal" (a relay-multiplexed socket, a test double). Node treated the unknown case
// as "assume behind": it fell back to a snapshot at the byte threshold unconditionally, because a
// slow client on a transport without a signal would otherwise fall arbitrarily far behind.
func sinkBuffered(sink frameSink) (int64, bool) {
	if reporter, ok := sink.(bufferedReporter); ok {
		return reporter.Buffered(), true
	}
	return 0, false
}

func (w *wsSink) SendText(ctx context.Context, text string) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	w.pending.Add(int64(len(text)))
	defer w.pending.Add(-int64(len(text)))
	return w.ws.Write(wctx, websocket.MessageText, []byte(text))
}

func (w *wsSink) SendBinary(ctx context.Context, data []byte) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	w.pending.Add(int64(len(data)))
	defer w.pending.Add(-int64(len(data)))
	return w.ws.Write(wctx, websocket.MessageBinary, data)
}

func (w *wsSink) Close(code websocket.StatusCode, reason string) error {
	return w.ws.Close(code, reason)
}

// Server is the unified BySpace HTTP + WebSocket daemon server.
type Server struct {
	homeDir  string
	serverID string
	version  string
	// epoch is the process-level timeline epoch. It changes on every daemon start, so a client can
	// tell its cached sequence numbers are stale and must discard positions from the previous run.
	//
	// Every response and event that carries a cursor or a sequence has to stamp this one value.
	// There used to be a second field with the same meaning and a different format, and the two
	// disagreed: the client compares the epoch on a prompt index against the epoch it already holds
	// from the timeline cursor, so the chat outline saw every index as stale and never rendered.
	epoch string
	// startedAt and metrics back the 30s `ws_runtime_metrics` line, which is the only instrument
	// that says how many frames this daemon is sending and of what kind.
	startedAt time.Time
	metrics   *runtimeMetrics
	// bgCtx bounds work started by New that outlives a request. Close cancels it, so provider
	// probes do not keep running (and writing into the user home) after the server is gone.
	bgCtx    context.Context
	bgCancel context.CancelFunc
	bgWg     sync.WaitGroup
	// bgSpawnMu serializes a request-path bgWg.Add with the bgWg.Wait in Close: a WaitGroup Add may
	// not run concurrently with a Wait. bgSpawnClosing is set once, right before that Wait.
	bgSpawnMu      sync.Mutex
	bgSpawnClosing bool
	// directory orders the app's directory replica: projects, workspaces and agents each get a
	// sequence, and a deletion is remembered as a tombstone so a polling client can be told the row
	// is gone. See internal/workspace/directorysync.
	directory *directorysync.Service
	keyPair   e2ee.KeyPair
	pubKeyB64 string
	vapidKeys home.VAPIDKeys
	store     *store.Store
	schedules *schedule.Service
	chief     *chiefBridge
	// prStatus keeps the PR status of every live checkout fresh while a client is connected.
	prStatus *prStatusState
	webUI    *webui.Handler
	// startAtLoginApplier registers BySpace to start at login. The preference lives in the daemon
	// configuration; the registration is applied through this executor, which the process that
	// serves the daemon installs (see SetStartAtLoginApplier).
	startAtLoginMu           sync.Mutex
	startAtLoginApplier      func(enabled bool) error
	piCommand                string
	piSessionDir             string
	installations            *providerinstallation.Service
	accountUsageMu           sync.Mutex
	externalUsageReader      *providers.ExternalUsageReader
	externalUsageReports     map[string]*accountUsageState
	accountUsageReports      map[string]*accountUsageState
	fetchAccountUsageReports func(context.Context, providers.LaunchConfig) ([]providers.AccountUsage, error)

	mu                sync.Mutex
	agents            map[string]*managedPi
	terminals         map[uint8]*terminal.Session
	terminalSlotsByID map[string]uint8
	downloadTokens    map[string]downloadTokenEntry
	fileSubs          map[string]fileSubscription
	diffSubs          map[string]diffSubscription
	diffGeneration    uint64
	// Fixed stripes keep a subscription ID on one delivery lock across unregister/re-register.
	diffDeliveryLocks [256]sync.Mutex
	// checkoutStatusFingerprints remembers the last pushed dirty/branch state per checkout so the
	// poller does not re-broadcast an unchanged status every second.
	checkoutStatusFingerprints map[string]string
	// checkoutDiffStats caches each checkout's additions/deletions summary. The workspace
	// descriptor carries it for the composer's diff pill, and a descriptor is built on every
	// listing, so recomputing git there would be several processes per response.
	checkoutDiffStats map[string]*workspace.CheckoutDiffStat
	// checkoutGitRuntimes caches each checkout's branch, dirtiness and remote for the descriptor's
	// gitRuntime field. Built from the same checkout status the poller already reads, so a listing
	// never runs git per row and a branch switch still reaches the client.
	checkoutGitRuntimes map[string]map[string]any
	// submittedPromptSeqs remembers which timeline row this daemon wrote for each submitted prompt,
	// keyed by agent then the optimistic message identity. The provider echoes the prompt as a second
	// row carrying the same identity, and some providers reuse it as their own message id, so the seq
	// is the only thing that tells the two apart.
	submittedPromptMu   sync.Mutex
	submittedPromptSeqs map[string]map[string]int
	// skillsQueue applies skills commands in arrival order. Each one takes a snapshot of the skills
	// on disk, decides a plan from it, and then copies and deletes to match; two of them interleaved
	// apply plans computed from each other's half-finished state, and a plain mutex would let
	// whichever goroutine reached the lock first decide which selection survives. Node chains every
	// command onto one promise queue for the same reason.
	skillsQueue *serialQueue
	// embeddedSkills leases the extracted copy of the embedded skills bundle once a skills
	// command needs it. Close releases it only after the skills queue has drained accepted commands.
	embeddedSkillsMu     sync.Mutex
	embeddedSkills       *bundledSkillsLease
	embeddedSkillsClosed bool
	// workspaceStatusBuckets caches each workspace's aggregated state bucket. The descriptor
	// carries it, and a listing builds one descriptor per row, so aggregating every agent per
	// row would turn one response into N record scans. Refreshed wherever an agent or a
	// pending permission changes.
	workspaceStatusBuckets map[string]string
	// workspaceStatusEnteredAt and workspaceActivityAt cache the RFC3339 transition and latest
	// activity timestamps per workspace so live sidebar buckets and Done rows sort by recency.
	workspaceStatusEnteredAt map[string]string
	workspaceActivityAt      map[string]string
	checkoutShortHeadSHAs    map[string]string
	// pendingInitialAgentDeadlines keeps newly created workspaces paired with an initial
	// agent request in the Running bucket until the agent record lands or the grace window expires.
	pendingInitialAgentDeadlines map[string]time.Time
	connections                  map[frameSink]bool
	// mcpCaptureSinks are temporary tool-executor sinks that receive broadcasts while a tool call
	// runs. They are not admitted client sessions and carry no presence/client metadata.
	mcpCaptureSinks map[frameSink]struct{}
	// timelineViews holds each socket's viewed-agent set from
	// agent.timeline.set_subscription.request. It scopes agent_stream to the chats a
	// client is actually showing; without it every socket receives every agent's tokens.
	timelineViews map[frameSink]map[string]bool
	// directorySyncSinks records which sockets sent a directory cursor. Those sockets understand
	// per-row sequences, so live updates for them carry `generation` and `seq`; a socket that never
	// sent one does not, and stamping it anyway would claim a cursor position it does not hold.
	directorySyncSinks map[frameSink]bool
	pollStop           chan struct{}
	// checkoutSetWake asks the checkout observer to re-read which checkouts it follows. It is
	// buffered to one so a burst of new workspaces costs one pass.
	checkoutSetWake  chan struct{}
	checkoutObserver *checkoutObserver
	// observation watches working trees and git metadata. Nil on a platform with no backend.
	observation *observationService
	// gitInvalidations coalesces classified git metadata changes into refreshes.
	gitInvalidations *gitInvalidationQueue
	// gitRefs answers whether a rewritten ref names a different commit.
	gitRefs *gitRefProbe
	// diffEngine computes each checkout comparison once and hands every revision to the panes
	// that asked for it.
	diffEngine *gitdiff.Engine
	// diffRefreshed names the last revision whose derived facts (dirty push, diff stat) were
	// refreshed, so several panes on one comparison refresh them once.
	diffRefreshed map[gitdiff.Key]uint64
	// diffSent names the revision at which each pane last received each path's body. Files whose
	// identity did not move are absent from the next Bodies frame.
	diffSent         map[string]map[string]uint64
	allowedHostnames []string
	// agentLoads deduplicates concurrent cold-start attempts for one agent.
	agentLoads map[string]*agentLoad
	// startProviderSession is the launch seam every agent session goes through. New sets it to
	// providers.StartProviderSession; a test sets it on the instance it builds to inspect a launch
	// without spawning a provider.
	startProviderSession func(providers.LaunchConfig) (providers.ManagedSession, error)
	// idleCleanup collects a runtime that has been idle for an hour. It reads the daemon setting
	// on every pass, so switching collection off or on takes effect without a restart.
	idleCleanup *idlecleanup.Cleanup
	// lifecycleMutations counts archive, delete, restart and discard operations per agent. A
	// runtime whose count is non-zero is being replaced, so it must not be collected underneath.
	lifecycleMutations map[string]int
	// idleGates holds one closed-on-release channel per agent whose runtime a collection is closing.
	// A prompt or a lifecycle mutation waits on it instead of racing the close.
	idleGates map[string]chan struct{}
	// lifecycleGates holds one closed-on-release channel while a lifecycle mutation (restart,
	// handoff, reload) is replacing an agent's runtime. Those mutations block prompt admission and
	// new loads until the replacement is complete.
	lifecycleGates map[string]chan struct{}
	// closing rejects new session loads before the final agent snapshot.
	closing bool
	// agentPersistenceClosing is set only after active provider event deliveries drain.
	agentPersistenceMu      sync.Mutex
	agentPersistenceClosing bool
	// agentPersistence keeps native-handle writes and Chief post-event work from outliving shutdown.
	agentPersistence sync.WaitGroup
	// terminalUnsubscribers lets a socket detach from terminal output; without it every
	// subscribe leaked a permanent callback.
	terminalUnsubscribers map[frameSink]map[string][]func()
	// terminalDelivered is how far each socket has caught up on a terminal's output. It outlives
	// the subscription so a re-subscribe with `restore.resume` can replay the gap instead of
	// resetting a grid the client still holds.
	terminalDelivered map[frameSink]map[string]int64
	listenAddr        string
	// relay owns the relay connection's lifecycle so settings changes take effect without a
	// restart.
	relay *relayRuntime
	// relayOverride is a --relay flag that outranks the stored config.
	relayOverride string
	// relayUseTLS mirrors --relay-use-tls, which the stored config cannot express for a
	// flag-only endpoint.
	relayUseTLS bool
	// connectionPresence is what each connected connection last reported in connection_heartbeat: whether
	// the app is visible, what it is focused on, when the user last acted. The attention policy
	// picks from it the one connection that shows an in-app notification, or none and a push.
	connectionPresence map[frameSink]attention.ConnectionPresence
	// sinkPermissions holds the granted permissions per connection. A connection absent from
	// this map acts as the owner, which is how a direct local connection behaves.
	sinkPermissions map[frameSink][]string
	// sinkAgentIDs is the authenticated per-agent identity for a socket.
	sinkAgentIDs    map[frameSink]string
	sinkAuthMethods map[frameSink]string
	// passwords owns the live daemon password lifecycle; nil on minimal test servers.
	passwords *daemonPasswordStore
	// sinkClients holds the admitted client session metadata shown in Devices.
	sinkClients map[frameSink]*connectedClientSession
	// clientSessions holds live and reconnect-grace sessions by session ID and session key.
	clientSessions         map[string]*connectedClientSession
	clientSessionsByKey    map[clientSessionKey]*connectedClientSession
	clientDisconnectTimers map[string]*time.Timer
	// clientSubscriptions maps observing sockets to their daemon.clients.changed subscription.
	clientSubscriptions map[frameSink]daemonClientsSubscription
	// sinkTransports and sinkRemoteIPs describe how an admitted socket reached the daemon.
	sinkTransports     map[frameSink]string
	sinkRemoteIPs      map[frameSink]string
	sinkLocalEndpoints map[frameSink]string
	sinkUserAgents     map[frameSink]string
	sinkProducers      map[frameSink]producerIdentity
	sinkSourceIDs      map[frameSink]string
	// sinkPermissionCeilings preserves the hello sessionPermissions ceiling across account updates.
	sinkPermissionCeilings map[frameSink][]string
	// listeners owns extra TCP listeners (Tailscale among them) when the daemon process attaches it.
	listeners           *daemon.DaemonListeners
	getTailscaleNetwork func() daemon.TailscaleNetwork
	tailscaleSetMu      sync.Mutex
	// ownerSinks marks sockets accepted by the OS-authenticated owner IPC listener.
	ownerSinks map[frameSink]bool
	// access owns accounts, policy and avatars; sinkAccountIDs/sinkCredentialIDs identify sessions.
	access              *accessService
	accessSubscriptions map[frameSink]string
	sinkScopes          map[frameSink]*sessionAccessScope
	sinkAccountIDs      map[frameSink]string
	sinkCredentialIDs   map[frameSink]string
	sinkProvenDevices   map[frameSink]provenDeviceIdentity
	pendingChallenges   map[frameSink]*pendingHelloChallenge
	// connected hosts registry, observers, and the host-link channels/routes multiplexed over sockets.
	connectedHosts              *connectedHosts
	hostsSubscriptions          map[frameSink]string
	hostLinkChannels            map[string]*hostLinkChannel
	hostRoutes                  map[string]*serverHostRoute
	hostLinkFlowMu              sync.Mutex
	hostLinkFlowBytes           map[frameSink]int64
	hostLinkOutputMu            sync.Mutex
	hostLinkOutputBytes         map[frameSink]int64
	sinkRouted                  map[frameSink]bool
	sinkServesHostLink          map[frameSink]bool
	networkTunnel               *networkTunnelService
	tunnelSessions              map[frameSink]*networkTunnelSession
	tunnelManager               *tunnelExposureManager
	tunnelExposureSubscriptions map[frameSink]string
	mcpServer                   *mcpServerRuntime
	mcpConfigMu                 sync.Mutex
	mcpStatusSubscriptions      map[frameSink]mcpWSSubscription
	mcpAccessSubscriptions      map[frameSink]mcpWSSubscription
	agentCredentialMu           sync.Mutex
	agentCredentials            *agentCredentialStore
	agentMCPMu                  sync.Mutex
	agentMCPTokens              *agentMCPTokenStore
	agentMCPLaunching           map[string]bool
	// relayAuthPending_ marks relay connections that have not yet proven a password inside the
	// encrypted channel. They hold nothing until they do (see authz.go).
	relayAuthPending_ map[frameSink]bool
	// relayPasswordAuthed marks operator relay sockets that proved the daemon password.
	relayPasswordAuthed map[frameSink]bool
	// pushHTTPClient overrides the push transport; a test harness needs to reach a local
	// TLS push service without a trusted certificate.
	pushHTTPClient *http.Client
	pushRegistry   pushRegistry
	// pendingUploads holds in-flight chunked uploads, keyed by request id.
	pendingUploads map[string]*pendingUpload
	// lastConfigSnapshot is the config as of the previous reload, so the next reload can say
	// which paths changed.
	lastConfigSnapshot map[string]any
	corsMu             sync.RWMutex
	corsCache          []string
	setupSnapshots     map[string]*setupSnapshot
	workspaceScripts   map[string]*workspaceScript
	// labelSubscribers are sinks that asked for incremental label updates.
	labelSubscribers map[frameSink]bool

	// projectIcons holds the icon snapshot behind the last projectIconRevision sent for each project
	// (projectID -> store.ProjectIconSnapshot), so project.icon.get serves the bytes that revision
	// names (Node's ProjectIconReader). Its own map, not s.mu: descriptors are built under s.mu.
	projectIcons sync.Map
	// setupRuns guards against two concurrent setup runs for one workspace.
	setupRunsMu                     sync.Mutex
	setupRuns                       map[string]*workspaceSetupRun
	deleteOwnedWorktree             func(context.Context, string, string, func() error) error
	beforeWorktreeWorkspaceRegister func(string)
	worktreeLifecycleLocks          sync.Map
	workspaceOperations             workspaceOperations
	// controlRequests receives a client's restart/stop ask. The process owner listens: the
	// executable that started the daemon. A server cannot restart itself.
	controlRequests chan ControlRequest
	// controlQueue holds the asks waiting for the owner, oldest first, and controlDraining reports
	// whether a goroutine is handing them over. An ask is never turned away because another one is
	// still waiting.
	controlMu       sync.Mutex
	controlQueue    []queuedControlRequest
	controlDraining bool
	// update is the daemon's own update core: what a lookup found, what is installed and waiting
	// for a restart, and the phase of a run in flight. Every door renders its snapshot.
	update *UpdateCore
	// idleRestartCommitted fences new prompt and setup admissions under mu.
	idleRestartCommitted bool
	// updateExecutable is the binary an install replaces; empty resolves the running one.
	updateExecutable string
	// updateNow and updateWatchInterval are the clock and cadence the update watcher runs on.
	updateNow           func() time.Time
	updateWatchInterval time.Duration
	updateWatchOnce     sync.Once
	// notifiedChildren records which (child, reason) pairs already prompted their parent.
	notifiedChildren   map[string]bool
	notifiedChildrenMu sync.Mutex
	scriptPorts        *servicePortAllocator
	idempotentAgents   map[string]string
	cachedPiModels     []pi.CatalogModel
	// cachedPiModelsCwd records which directory the cached model list was probed in: a different
	// project can expose different models, so the cache must not outlive its context.
	cachedPiModelsCwd    string
	cachedPiLaunch       string
	cachedPiCommands     []pi.SlashCommand
	providerAvailability providerAvailabilityState
	// providerCatalogMu guards providerCatalogValue, which is the provider snapshot served to
	// clients. It has its own lock: building one shells out to every provider CLI, and holding s.mu
	// for that would stall every other request.
	providerCatalogMu        sync.Mutex
	providerCatalogPublishMu sync.Mutex
	// catalogCacheWriteMu orders cache snapshots and file writes without holding
	// providerCatalogMu across disk I/O. Write paths take it before providerCatalogMu.
	catalogCacheWriteMu        sync.Mutex
	providerCatalogs           map[string]*providerCatalog
	providerCatalogCacheLoaded bool
	providerCatalogCacheClosed bool
	providerCatalogDiscovered  map[string]bool
	// Builds reserve sequence numbers before probing. Full-scope publication is ordered by ticket;
	// disjoint provider results merge atomically. Invalidation retires every reserved ticket.
	providerCatalogSeq       uint64
	providerCatalogPublished map[string]uint64
	providerCatalogFloor     uint64
	// The scope marker deduplicates warmup scheduling only; all probes reserve their provider.
	// Invalidation wakes waiters and detaches retired reservations without waiting for old probes.
	providerCatalogRefreshing         map[string]chan struct{}
	providerCatalogProviderRefreshing map[string]map[string]*providerCatalogProviderFlight
	providerCatalogInvalidated        chan struct{}
	checkoutProbes                    map[*checkoutProbe]struct{}
	pausedCheckouts                   map[string]int
	// providerCatalogProbeTimeout bounds each admitted provider probe; zero uses the 30s default.
	providerCatalogProbeTimeout time.Duration
	providerCatalogProbes       providerCatalogProbeState
	providerCatalogDirectories  providerCatalogDirectoryState
	// providerCatalogBuilder is an explicit probe seam for lifecycle tests; production uses the
	// provider registry builder directly. providerCatalogWaitStarted synchronizes the single-flight
	// test with the wait branch, so its concurrency assertion needs no timing window.
	providerCatalogBuilder     func(context.Context, map[string]any, string, []string) *providerCatalog
	providerCatalogWaitStarted func()
	providerCatalogSchedule    *providerRefreshSchedule
	providerCatalogBuildWg     sync.WaitGroup
	skipProviderCatalogWarmup  bool

	namingGenerator naming.Generator
	autoNameMu      sync.Mutex
	autoNameFlights map[string]*autoNameFlight
	autoNameWg      sync.WaitGroup
}

// New creates and initializes a BySpace daemon Server rooted at opts.HomeDir.
func New(opts Options) (*Server, error) {
	homeDir, err := home.Resolve(opts.HomeDir)
	if err != nil {
		return nil, err
	}
	serverID, err := home.GetOrCreateServerID(homeDir)
	if err != nil {
		return nil, err
	}
	kp, pubB64, err := home.LoadOrCreateKeyPair(homeDir)
	if err != nil {
		return nil, err
	}
	vapidKeys, _ := home.LoadOrCreateVAPIDKeys(homeDir)
	ver := strings.TrimSpace(opts.Version)
	if ver == "" {
		ver = "dev"
	}
	ui := opts.WebUI
	if ui == nil {
		// The daemon always serves the interface it ships with: there is no deployment that runs
		// without it, so there is no flag to turn it off and no directory to serve instead.
		ui = webui.NewHandler("")
	}
	if ui != nil {
		ui = ui.WithConnectionHint("BySpace").WithServerID(serverID)
	}

	st := store.New(homeDir)
	st.SetServerID(serverID)
	initialPasswordHash, passwordManagedByEnv, passwordErr := initialDaemonPassword(st)
	if passwordErr != nil {
		return nil, passwordErr
	}
	passwordStore := newDaemonPasswordStore(daemonPasswordStoreOptions{
		initialHash:  initialPasswordHash,
		managedByEnv: passwordManagedByEnv,
		persistHash:  func(hash string) error { return st.SetDaemonPasswordHash(hash) },
	})
	accessSvc, accessErr := newAccessService(homeDir, func() daemonPasswordStatus {
		return passwordStore.getStatus()
	})
	if accessErr != nil {
		return nil, accessErr
	}
	accessSvc.recordPasswordLogin()
	// E2E specs assert exact workspace counts, so the daemon-owned Chief workspace must be
	// suppressible: with it present every count shifts by one.

	// A home can lose its workspace registry while agent records survive (partial copy, failed
	// write, an upgraded install). Rebuilding from the agents is the difference between an empty
	// sidebar and a usable one.
	_, _ = st.RebuildWorkspaceRegistryFromAgents()

	if strings.TrimSpace(os.Getenv("BYSPACE_DISABLE_HOME_WORKSPACE")) != "1" {
		homeCwd := filepath.Join(homeDir, store.HomeWorkspaceDirName)
		if raw, _ := st.LoadDaemonConfig()["chief"].(map[string]any); raw != nil {
			if configured := chief.ParseConfigMap(raw).Workspace; configured != "" {
				homeCwd = configured
			}
		}
		_ = st.EnsureHomeWorkspaceAt(serverID, homeCwd)
	}
	srv := &Server{
		providerCatalogs:            make(map[string]*providerCatalog),
		controlRequests:             make(chan ControlRequest, 1),
		updateNow:                   opts.UpdateClock,
		updateWatchInterval:         opts.UpdateWatchInterval,
		updateExecutable:            opts.UpdateExecutable,
		homeDir:                     homeDir,
		listenAddr:                  opts.ListenAddr,
		relay:                       newRelayRuntime(),
		relayOverride:               strings.TrimSpace(opts.RelayOverride),
		relayUseTLS:                 opts.RelayUseTLS,
		serverID:                    serverID,
		version:                     ver,
		epoch:                       fmt.Sprintf("ep_%d", time.Now().UnixMilli()),
		startedAt:                   time.Now(),
		metrics:                     newRuntimeMetrics(),
		directory:                   directorysync.NewService(),
		keyPair:                     kp,
		pubKeyB64:                   pubB64,
		vapidKeys:                   vapidKeys,
		store:                       st,
		passwords:                   passwordStore,
		access:                      accessSvc,
		webUI:                       ui,
		piCommand:                   opts.PiCommand,
		piSessionDir:                opts.PiSessionDir,
		agents:                      make(map[string]*managedPi),
		terminals:                   make(map[uint8]*terminal.Session),
		terminalSlotsByID:           make(map[string]uint8),
		downloadTokens:              make(map[string]downloadTokenEntry),
		setupSnapshots:              make(map[string]*setupSnapshot),
		workspaceScripts:            make(map[string]*workspaceScript),
		scriptPorts:                 newServicePortAllocator(),
		agentLoads:                  make(map[string]*agentLoad),
		lifecycleMutations:          make(map[string]int),
		terminalUnsubscribers:       make(map[frameSink]map[string][]func()),
		terminalDelivered:           make(map[frameSink]map[string]int64),
		idempotentAgents:            make(map[string]string),
		fileSubs:                    make(map[string]fileSubscription),
		diffSubs:                    make(map[string]diffSubscription),
		connections:                 make(map[frameSink]bool),
		sinkClients:                 make(map[frameSink]*connectedClientSession),
		clientSessions:              make(map[string]*connectedClientSession),
		clientSessionsByKey:         make(map[clientSessionKey]*connectedClientSession),
		clientDisconnectTimers:      make(map[string]*time.Timer),
		clientSubscriptions:         make(map[frameSink]daemonClientsSubscription),
		sinkTransports:              make(map[frameSink]string),
		sinkRemoteIPs:               make(map[frameSink]string),
		sinkLocalEndpoints:          make(map[frameSink]string),
		sinkUserAgents:              make(map[frameSink]string),
		getTailscaleNetwork:         opts.GetTailscaleNetwork,
		ownerSinks:                  make(map[frameSink]bool),
		accessSubscriptions:         make(map[frameSink]string),
		sinkScopes:                  make(map[frameSink]*sessionAccessScope),
		sinkAccountIDs:              make(map[frameSink]string),
		sinkCredentialIDs:           make(map[frameSink]string),
		sinkProvenDevices:           make(map[frameSink]provenDeviceIdentity),
		sinkSourceIDs:               make(map[frameSink]string),
		pendingChallenges:           make(map[frameSink]*pendingHelloChallenge),
		mcpStatusSubscriptions:      make(map[frameSink]mcpWSSubscription),
		mcpAccessSubscriptions:      make(map[frameSink]mcpWSSubscription),
		agentMCPTokens:              newAgentMCPTokenStore(homeDir),
		agentMCPLaunching:           make(map[string]bool),
		hostsSubscriptions:          make(map[frameSink]string),
		hostLinkChannels:            make(map[string]*hostLinkChannel),
		tunnelSessions:              make(map[frameSink]*networkTunnelSession),
		tunnelExposureSubscriptions: make(map[frameSink]string),
		hostRoutes:                  make(map[string]*serverHostRoute),
		sinkRouted:                  make(map[frameSink]bool),
		sinkServesHostLink:          make(map[frameSink]bool),
		timelineViews:               make(map[frameSink]map[string]bool),
		connectionPresence:          make(map[frameSink]attention.ConnectionPresence),
		directorySyncSinks:          make(map[frameSink]bool),
		pollStop:                    make(chan struct{}),
		gitInvalidations:            newGitInvalidationQueue(),
		gitRefs:                     newGitRefProbe(),
		diffEngine:                  gitdiff.New(),
		skillsQueue:                 newSerialQueue(),
		startProviderSession:        providers.StartProviderSession,
		skipProviderCatalogWarmup:   opts.SkipProviderCatalogWarmup,
		externalUsageReports:        make(map[string]*accountUsageState),
		externalUsageReader:         providers.NewExternalUsageReader(opts.UsageTransport),
		accountUsageReports:         make(map[string]*accountUsageState),
	}
	srv.fetchAccountUsageReports = srv.fetchNativeAccountUsageReports
	srv.installations = providerinstallation.New(providerinstallation.Options{Resolve: srv.installationLaunch, OnUpdated: func(string) { srv.invalidateProviderCatalogs() }})
	srv.update = NewUpdateCore(ver, srv.updateExecutablePath)
	srv.access.onAccountsChange = srv.notifyAccessAccountsChanged
	srv.networkTunnel = newNetworkTunnelService(networkTunnelServiceOptions{})
	srv.tunnelManager = newTunnelExposureManager()
	_ = srv.tunnelManager.registerProvider(newCloudflaredTunnelProvider())
	_ = srv.tunnelManager.registerProvider(newTailscaleFunnelProvider())
	srv.tunnelManager.subscribe(srv.handleTunnelExposureEvent)
	srv.connectedHosts = newConnectedHosts(homeDir, srv)
	srv.connectedHosts.onChanged = srv.notifyHostsChanged
	srv.connectedHosts.startAll()
	// BYSPACE_HOSTNAMES / BYSPACE_ALLOWED_HOSTS accept a comma-separated allow-list, and
	// config.daemon.hostnames takes precedence when present.
	srv.allowedHostnames = resolveAllowedHostnames(st)
	srv.skillsQueue.start()
	srv.lastConfigSnapshot = srv.daemonConfigSnapshot()
	srv.schedules = schedule.NewService(homeDir, srv.scheduleHooks())
	srv.prStatus = newPRStatusState()
	srv.bgCtx, srv.bgCancel = context.WithCancel(context.Background())
	// Build the catalog before anyone asks for it. Proving which providers are installed and
	// discovering their models runs each CLI, and a client that asks first must not wait for that
	// probe — it reads the spec-only catalog until this lands.
	if !srv.skipProviderCatalogWarmup {
		srv.startProviderCatalogBuild("")
		srv.startProviderCatalogRefreshScheduler()
	}

	// Nothing else drives file and git-diff subscriptions. Without this loop they are
	// registered and then never fire, so an open editor never sees a file change made by an
	// agent, and the diff panel never refreshes.

	srv.startFilePoller()
	// A relay configured in settings must connect at boot, not only when a CLI flag is passed.
	srv.ApplyRelayConfig(context.Background())
	// Terminal tabs are recreated at startup from the persisted metadata. The processes and their
	// scrollback are gone — nothing can bring a shell back — but the tabs are not: reopening the
	// app should show the terminal the user was using, with its original id so the client's saved
	// layout still resolves.
	srv.restorePersistedTerminals()
	// Skill auto-update deliberately does not run here. Constructing a server is also how tests and
	// the offline pairing command build one, and this maintenance writes under the real user home
	// (~/.agents/skills, ~/.claude/skills) — running the suite installed the reference skill into the
	// developer's machine. The daemon entry points call AutoUpdateInstalledSkills after New instead.

	srv.startRuntimeMetrics()
	srv.startIdleRuntimeCleanup()
	srv.startBackgroundGitFetch()
	srv.startObservation()
	srv.startCheckoutObservation()
	srv.chief = newChiefBridge(srv)
	if opts.ChiefIdleSweepInterval > 0 {
		srv.chief.idleSweepInterval = opts.ChiefIdleSweepInterval
	}
	srv.chief.Start()
	srv.startChiefIdleSweep()
	// Last: recovering an interrupted run archives its workspace, which needs the rest of the
	// server. Then the clock fires due schedules every second.
	srv.mcpServer = newMCPServerRuntime(srv)
	srv.mcpServer.start()
	srv.schedules.Start()
	return srv, nil
}

func (s *Server) ServerID() string     { return s.serverID }
func (s *Server) PublicKeyB64() string { return s.pubKeyB64 }
func (s *Server) HomeDir() string      { return s.homeDir }
func (s *Server) Store() *store.Store  { return s.store }

// Close shuts down any live Pi agent subprocesses and PTY sessions.
func (s *Server) Close() error {
	// Reject new skills commands immediately and drain the accepted ones in FIFO order while the
	// rest of the server is still available for them to finish.
	if s.skillsQueue != nil {
		s.skillsQueue.stop()
	}
	s.closeProviderAvailability()
	if s.installations != nil {
		s.installations.Close()
	}
	if s.mcpServer != nil {
		s.mcpServer.stop()
	}
	s.agentMCPMu.Lock()
	mcpTokens := s.agentMCPTokens
	s.agentMCPLaunching = nil
	s.agentMCPMu.Unlock()
	if mcpTokens != nil {
		if err := mcpTokens.clear(); err != nil {
			slog.Warn("could not clear agent MCP capability tokens", "error", err)
		}
	}
	if s.networkTunnel != nil {
		s.networkTunnel.close()
	}
	if s.tunnelManager != nil {
		s.tunnelManager.close()
	}
	if s.connectedHosts != nil {
		s.connectedHosts.close()
	}
	s.closeProviderCatalogCache()
	if s.relay != nil {
		s.relay.Stop()
	}
	if s.bgCancel != nil {
		s.bgCancel()
	}
	// Provider catalog discovery can start an OpenCode server after shutdown begins. Closing the
	// cache and cancelling background work prevents new discovery commits and stops scheduled probes.
	// Wait for started builds after agent persistence drains, before shutting down shared OpenCode pools.
	providers.ShutdownClaudeModelDiscoveries()
	if s.chief != nil {
		s.chief.Close()
	}
	if s.schedules != nil {
		s.schedules.Stop()
	}
	s.closePRStatus()

	// Tunnels hold local listeners and a reconnect loop per peer. Closing the server has to stop
	// both, or the daemon leaves ports bound and keeps dialling the relay after shutdown — and every
	// test that enables tunnels inherits a goroutine that outlives the test.
	s.mu.Lock()
	listeners := s.listeners
	s.mu.Unlock()
	if listeners != nil {
		listeners.Stop()
	}

	// Stop the subscription poller before tearing down state it reads.
	select {
	case <-s.pollStop:
	default:
		close(s.pollStop)
	}
	if s.observation != nil {
		s.observation.close()
	}
	s.mu.Lock()
	idleCleanup := s.idleCleanup
	s.mu.Unlock()
	if idleCleanup != nil {
		idleCleanup.Close()
	}
	// A handler that is not tracked by bgWg can still be finishing and spawn background work.
	// Closing the gate first keeps its Add from racing the Wait below.
	s.bgSpawnMu.Lock()
	s.bgSpawnClosing = true
	s.bgSpawnMu.Unlock()
	s.bgWg.Wait()
	s.diffEngine.Close()
	s.mu.Lock()
	s.closing = true
	for id, timer := range s.clientDisconnectTimers {
		timer.Stop()
		delete(s.clientDisconnectTimers, id)
	}
	agents := make([]*managedPi, 0, len(s.agents))
	for _, a := range s.agents {
		agents = append(agents, a)
	}
	terms := make([]*terminal.Session, 0, len(s.terminals))
	for _, t := range s.terminals {
		terms = append(terms, t)
	}
	sinks := make([]frameSink, 0, len(s.connections))
	for sink := range s.connections {
		sinks = append(sinks, sink)
	}
	s.mu.Unlock()

	// Tell connected clients why the socket is going away before the process exits, so the
	// app shows "host shut down" instead of a silent disconnect it retries forever.
	// Fire and forget: Close writes a frame and blocks if the peer is not reading.
	for _, sink := range sinks {
		go func(sk frameSink) { _ = sk.Close(wsCloseServerShutdown, "Server shutting down") }(sink)
	}

	var closeErrors []error
	for _, a := range agents {
		if a.session == nil {
			continue
		}
		// Shutting down is a deliberate close: the provider's process_exit must not mark every
		// loaded agent failed and raise an attention badge on the way out.
		a.closing.Store(true)
		// ACP and Codex Close is deliberately nonblocking inside an event callback. Drain that
		// callback before closing the launch gate so its valid completion persistence is counted.
		if session, ok := a.session.(interface{ CloseAndWait() error }); ok {
			if err := session.CloseAndWait(); err != nil {
				closeErrors = append(closeErrors, err)
			}
		} else if err := a.session.Close(); err != nil {
			closeErrors = append(closeErrors, err)
		}
	}
	s.agentPersistenceMu.Lock()
	s.agentPersistenceClosing = true
	s.agentPersistenceMu.Unlock()
	// No Add can race this Wait now. No server mutex is held: persistence needs it for its
	// liveness check, and already-registered writes are still allowed to finish.
	s.agentPersistence.Wait()
	s.providerCatalogBuildWg.Wait()
	// The shared `opencode serve` process outlives individual agents, so it is stopped here rather
	// than in an agent's Close. Without this the daemon exits and leaves an orphaned server holding a
	// port until the machine restarts.
	providers.ShutdownOpenCodePool()
	for _, t := range terms {
		_ = t.Close()
	}
	if err := s.closeEmbeddedSkills(); err != nil {
		closeErrors = append(closeErrors, fmt.Errorf("release embedded skills: %w", err))
	}
	return errors.Join(closeErrors...)
}

// ServeHTTP handles /health, /ws, and embedded/external Web UI routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// CORS mirrors archive/packages/server/src/server/bootstrap.ts: an allow-list from
	// config.daemon.cors.allowedOrigins plus BYSPACE_CORS_ORIGINS, "*" honouring any
	// origin, and preflight answering 204. The web app is normally same-origin, but
	// cross-origin browser sessions (Metro dev server, hosted PWA against a LAN daemon)
	// are exactly what E2E and self-hosting rely on.
	if s.applyCORS(w, r) {
		return
	}
	// DNS-rebinding guard: a browser page on evil.example that resolves to 127.0.0.1 sends
	// Host: evil.example, which a loopback-only daemon would otherwise accept. Reject any Host
	// that is not loopback, the configured allow-list, or an IP literal.
	if !s.hostAllowed(r.Host) {
		http.Error(w, "Forbidden host", http.StatusForbidden)
		return
	}

	if isAgentMCPRoute(r.URL.Path) {
		s.serveAgentMCP(w, r)
		return
	}
	// The old /mcp/agents alias is retired; it must never fall through to the
	// web UI SPA fallback or serve the internal agent endpoint.
	if r.URL.Path == "/mcp/agents" || strings.HasPrefix(r.URL.Path, "/mcp/agents/") {
		writeMCPJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
		return
	}
	if s.mcpServer != nil && s.mcpServer.ServeHTTP(w, r) {
		return
	}

	// The bundled web UI is served before auth, so the app shell and its assets load without the
	// daemon password while every API and WebSocket call behind it stays protected. Auth first made
	// the local UI unreachable in the one situation it exists for: a browser opened at
	// http://127.0.0.1:6777 answers `{"error":"Unauthorized"}` and a password box it never gets.
	//
	// Safe because TryServe refuses /api, /public, /ws, /health and /_byspace itself.
	if s.webUI != nil && s.webUI.TryServe(w, r) {
		return
	}

	// Password auth. The daemon is reachable from anything that can open a loopback
	// connection, and a relay/tunnel extends that; an operator who sets a password expects it
	// to be enforced.
	if path := r.URL.Path; path != "/ws" && !ShouldBypassBearerAuth(r.Method, path) {
		// Enforcement is triggered by a password alone. Owner IPC connections are authenticated by
		// the OS (socket ownership / pipe DACL), so they bypass the HTTP bearer check.
		passwordSet := s.daemonPasswordHash() != ""
		protected := passwordSet || (s.access != nil && s.access.isProtected())
		if protected && !IsOwnerRequest(r) {
			token, ok := requestBearerToken(r)
			if !ok || !passwordSet {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"Unauthorized"}`))
				return
			}
			verification := s.verifyDaemonPassword(token)
			if verification.Throttled {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"Too many authentication attempts"}`))
				return
			}
			if !verification.OK {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"Unauthorized"}`))
				return
			}
		}
	}

	if r.URL.Path == "/health" || r.URL.Path == "/api/health" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// relay is the connection actually in use, not what config.json says.
		//
		// `daemon status` reported the configured endpoint, so a daemon started with `--relay`
		// showed the old address while connecting to the new one — a command that exists to report
		// runtime state reading intent instead. /health is the only thing the CLI probes, so the
		// live answer has to travel with it.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":    "ok",
			"serverId":  s.serverID,
			"version":   s.version,
			"relay":     s.relayRuntimeState(),
			"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
		})
		return
	}

	if r.URL.Path == "/api/status" {
		hostname, _ := os.Hostname()
		passwordStatus := daemonPasswordStatus{Configured: s.daemonPasswordHash() != ""}
		if s.passwords != nil {
			passwordStatus = s.passwords.getStatus()
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		apiTailscale, apiExtraListeners := s.listenerStatusPayload(s.localEndpointFromHTTPRequest(r), false)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":               "server_info",
			"serverId":             s.serverID,
			"hostname":             hostname,
			"version":              s.version,
			"machineKind":          detectHostMachineKind(),
			"listen":               r.Host,
			"tailscale":            apiTailscale,
			"extraListeners":       apiExtraListeners,
			"relayEndpoints":       s.relayRuntimeEndpointStates(),
			"passwordConfigured":   passwordStatus.Configured,
			"passwordManagedByEnv": passwordStatus.ManagedByEnv,
			"localCredentialAuth":  IsOwnerRequest(r),
			"permissions":          authz.OwnerPermissions(),
			"currentAccount":       s.access.currentAccount("owner"),
			"features": map[string]any{
				"webPush":                  s.vapidKeys.PublicKey != "",
				"connectedClients":         true,
				"daemonPasswordManagement": s.passwords != nil,
				"daemonAccounts":           s.access != nil,
				"connectedHosts":           true,
				"hostMultiplexing":         true,
				"tailscale":                true,
				"mcpServer":                true,
				"mcpServerOAuth":           true,
				"networkTunnel":            true,
				"routedNetworkTunnel":      true,
				"workspaceScriptTunnels":   true,
				"tunnelProviders":          true,
				"daemonDiagnostics":        true,
			},
		})
		return
	}

	if r.URL.Path == "/api/files/download" {
		s.handleHTTPFileDownload(w, r)
		return
	}

	if r.URL.Path == "/api/terminal-activity" {
		s.handleHTTPTerminalActivity(w, r)
		return
	}

	if r.URL.Path == "/ws" {
		s.handleDirectWS(w, r)
		return
	}

	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte("Not found"))
}

func (s *Server) handleDirectWS(w http.ResponseWriter, r *http.Request) {
	// DNS-rebinding guard, on the WebSocket upgrade only — the same place the node daemon
	// applies it (websocket-server.ts). Applying it to every HTTP request breaks the app: the
	// web UI itself and its asset/API fetches are ordinary requests, and rejecting those makes
	// the daemon look disconnected.
	if !s.hostAllowed(r.Host) {
		http.Error(w, "Forbidden host", http.StatusForbidden)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(64 * 1024 * 1024)

	sink := &wsSink{ws: ws}
	s.setSinkUserAgent(sink, r.UserAgent())
	if IsOwnerRequest(r) {
		s.markOwnerSink(sink)
		s.setSinkTransport(sink, "local_ipc", "", "")
	} else {
		remoteIP := ""
		if host, _, splitErr := net.SplitHostPort(r.RemoteAddr); splitErr == nil {
			remoteIP = host
		}
		localEndpoint := ""
		if addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
			localEndpoint = addr.String()
		}
		transport := "direct"
		if IsLoopbackHost(remoteIP) {
			transport = "local"
		}
		if s.isTailscaleEndpoint(localEndpoint) {
			transport = "tailscale"
		}
		s.setSinkTransport(sink, transport, remoteIP, localEndpoint)
	}
	s.serveSessionOnSink(r.Context(), sink, func(ctx context.Context) (e2ee.Frame, error) {
		msgType, data, err := ws.Read(ctx)
		if err != nil {
			return e2ee.Frame{}, err
		}
		return e2ee.Frame{
			Data:     data,
			IsBinary: msgType == websocket.MessageBinary,
		}, nil
	})
}

// ConnectRelay maintains a v2 server-control connection to a Relay and spawns E2EE
// server-data sessions whenever a client connects.
// The relay watchdog's cadence is a variable so a test can observe several rounds without
// waiting half a minute. Nothing else changes them.
var (
	relayPingInterval = 10 * time.Second
	relayPingTimeout  = 5 * time.Second
)

func (s *Server) ConnectRelay(ctx context.Context, relayWSURL string) error {
	return s.connectRelay(ctx, relayWSURL, nil)
}

func (s *Server) connectRelay(ctx context.Context, relayWSURL string, onConnected func()) error {
	u, err := url.Parse(relayWSURL)
	if err != nil {
		return err
	}
	q := u.Query()
	q.Set("serverId", s.serverID)
	q.Set("role", "server")
	q.Set("v", "2")
	u.RawQuery = q.Encode()

	ctrlWS, _, err := websocket.Dial(ctx, u.String(), nil)
	if err != nil {
		return err
	}
	defer ctrlWS.CloseNow()
	if onConnected != nil {
		onConnected()
	}

	// A relay that vanishes without a FIN leaves the socket half-open: `Read` never returns and
	// `Close` never arrives, so the daemon believes it is still reachable while phones time out.
	// The protocol ping is the only probe that answers on an otherwise silent connection — the
	// control channel sends one `sync` and then nothing until a device connects. Treating a
	// successful pong as the liveness signal is what makes this a watchdog rather than a timer
	// that disconnects a healthy relay. Cloudflare answers ping at the edge without waking the
	// hibernated Durable Object, so this does not bill DO CPU.
	// Keep the ping loop and every forwarded data session in the supervisor's drain: when Stop
	// cancels this connection they must exit before the endpoint is reported stopped.
	var relayWork sync.WaitGroup
	controlCtx, stopControl := context.WithCancel(ctx)
	defer func() {
		stopControl()
		relayWork.Wait()
	}()
	relayWork.Go(func() {
		ticker := time.NewTicker(relayPingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-controlCtx.Done():
				return
			case <-ticker.C:
				pctx, cancel := context.WithTimeout(controlCtx, relayPingTimeout)
				err := ctrlWS.Ping(pctx)
				cancel()
				if err != nil && controlCtx.Err() == nil {
					ctrlWS.CloseNow()
					return
				}
			}
		}
	})

	// A connection ID may be reused before its previous data socket finishes
	// closing. Only the current session can remove that ID from the control map.
	type dataSession struct{ cancel context.CancelFunc }
	activeData := make(map[string]*dataSession)
	var dataMu sync.Mutex

	spawnData := func(cid string) {
		if cid == "" {
			return
		}
		dctx, cancel := context.WithCancel(controlCtx)
		session := &dataSession{cancel: cancel}
		dataMu.Lock()
		if prev := activeData[cid]; prev != nil {
			prev.cancel()
		}
		activeData[cid] = session
		dataMu.Unlock()

		relayWork.Go(func() {
			defer cancel()
			_ = s.serveRelayDataConn(dctx, relayWSURL, cid)
			dataMu.Lock()
			if activeData[cid] == session {
				delete(activeData, cid)
			}
			dataMu.Unlock()
		})
	}

	for {
		_, data, err := ctrlWS.Read(ctx)
		if err != nil {
			return err
		}
		var evt struct {
			Type          string   `json:"type"`
			ConnectionID  string   `json:"connectionId"`
			ConnectionIDs []string `json:"connectionIds"`
		}
		if json.Unmarshal(data, &evt) != nil {
			continue
		}
		switch evt.Type {
		case "sync":
			for _, cid := range evt.ConnectionIDs {
				spawnData(cid)
			}
		case "connected":
			spawnData(evt.ConnectionID)
		case "disconnected":
			dataMu.Lock()
			if session := activeData[evt.ConnectionID]; session != nil {
				session.cancel()
				delete(activeData, evt.ConnectionID)
			}
			dataMu.Unlock()
		}
	}
}

type e2eeSinkAdapter struct {
	ctx  context.Context
	raw  *wsSink
	sess *e2ee.DaemonSession
}

func (a *e2eeSinkAdapter) SendText(_ context.Context, text string) error {
	return a.sess.Send(e2ee.Frame{Data: []byte(text), IsBinary: false})
}

func (a *e2eeSinkAdapter) SendBinary(_ context.Context, data []byte) error {
	return a.sess.Send(e2ee.Frame{Data: data, IsBinary: true})
}

func (a *e2eeSinkAdapter) Close(code websocket.StatusCode, reason string) error {
	return a.raw.Close(code, reason)
}

// Buffered forwards the socket backlog so backpressure decisions work over the relay too.
func (a *e2eeSinkAdapter) Buffered() int64 { return a.raw.Buffered() }

type rawTransportAdapter struct {
	ctx context.Context
	raw *wsSink
}

func (r *rawTransportAdapter) SendText(text string) error {
	return r.raw.SendText(r.ctx, text)
}

func (r *rawTransportAdapter) SendBinary(data []byte) error {
	return r.raw.SendBinary(r.ctx, data)
}

func (r *rawTransportAdapter) Close(code int, reason string) error {
	return r.raw.Close(websocket.StatusCode(code), reason)
}

// Buffered forwards the socket backlog so backpressure decisions work over the relay too.
func (r *rawTransportAdapter) Buffered() int64 { return r.raw.Buffered() }

func (s *Server) serveRelayDataConn(ctx context.Context, relayWSURL, cid string) error {
	u, err := url.Parse(relayWSURL)
	if err != nil {
		return err
	}
	q := u.Query()
	q.Set("serverId", s.serverID)
	q.Set("role", "server")
	q.Set("v", "2")
	q.Set("connectionId", cid)
	u.RawQuery = q.Encode()

	ws, _, err := websocket.Dial(ctx, u.String(), nil)
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	ws.SetReadLimit(64 * 1024 * 1024)

	rawSink := &wsSink{ws: ws}
	e2eeSess := e2ee.NewDaemonSession(&rawTransportAdapter{ctx: ctx, raw: rawSink}, s.keyPair)
	adapter := &e2eeSinkAdapter{ctx: ctx, raw: rawSink, sess: e2eeSess}

	// A relay connection is reachable by anyone who saw the pairing offer, which carries the
	// serverId and public key but not the password. It starts with no permissions and proves its
	// credential in the encrypted hello. A host with no password does not serve relay sessions.
	s.setSinkTransport(adapter, "relay", "", "")
	s.relayAuthPending(adapter)

	// greeted: false. A relay socket starts unhandshaked, which keeps it out of every broadcast
	// until its hello is admitted. A socket that only proved its e2ee challenge key is a tunnel
	// peer: it exchanges tunnel frames point to point and must never receive session broadcasts
	// it did not ask for.
	s.serveSessionOnSinkGreeted(ctx, adapter, func(rctx context.Context) (e2ee.Frame, error) {
		for {
			msgType, data, err := ws.Read(rctx)
			if err != nil {
				fmt.Fprintf(os.Stderr, "relay data socket %s read ended: %v\n", cid, err)
				return e2ee.Frame{}, err
			}
			plain, err := e2eeSess.Receive(e2ee.Frame{
				Data:     data,
				IsBinary: msgType == websocket.MessageBinary,
			})
			if err != nil {
				_ = rawSink.Close(websocket.StatusInternalError, err.Error())
				return e2ee.Frame{}, err
			}
			if plain != nil {
				return *plain, nil
			}
		}
	}, false)
	return nil
}

func (s *Server) serveSessionOnSink(
	ctx context.Context,
	sink frameSink,
	readNext func(context.Context) (e2ee.Frame, error),
) {
	s.serveSessionOnSinkGreeted(ctx, sink, readNext, false)
}

// serveSessionOnSinkGreeted is serveSessionOnSink for a socket that already speaks for itself.
//
// A relay data socket is opened by the daemon on behalf of a remote client whose hello arrived over
// the relay's control channel — there is no client here to send one. Waiting for it meant the
// socket was closed after 15s with 4001 for every forwarded connection, which surfaced as the peer
// disconnecting immediately ("Server disconnected") and no byte ever crossing the tunnel.
//
// The node daemon does the same thing through `attachExternalSocket(..., initialHello)`: it seeds
// the hello instead of requiring one from the wire.
func (s *Server) serveSessionOnSinkGreeted(
	ctx context.Context,
	sink frameSink,
	readNext func(context.Context) (e2ee.Frame, error),
	greeted bool,
) {
	s.mu.Lock()
	s.connections[sink] = greeted
	s.mu.Unlock()
	s.notePRStatusConnectionsChanged()
	defer s.cleanupConnection(sink)

	// A socket that never sends `hello` holds a connection slot and a goroutine forever.
	// Node closes it after 15s with 4001; without the same deadline a half-open client (a
	// browser tab suspended before the handshake) accumulates until the daemon restarts.
	// A socket that never gets to hello still may not sit here forever. A relay peer is the
	// exception that has to survive: it never sends a password or a hello, it proves the e2ee
	// challenge and then speaks tunnel frames for as long as the tunnel lives. So the deadline
	// closes a socket that proved nothing, not one that merely stayed quiet.
	var helloDeadline *time.Timer
	if !greeted {
		helloDeadline = time.AfterFunc(wsHelloTimeout, func() {
			s.mu.Lock()
			accepted := s.connections[sink]
			s.mu.Unlock()
			if accepted {
				return
			}
			if s.tunnelSessions[sink] != nil {
				return
			}
			_ = sink.Close(wsCloseHelloTimeout, "Timed out waiting for hello")
		})
		defer helloDeadline.Stop()
	}

	for {
		frame, err := readNext(ctx)
		if err != nil {
			return
		}
		if tunnelSession := s.tunnelSessionForSink(sink); tunnelSession != nil {
			if frame.IsBinary {
				tunnelSession.handleBinaryFrame(frame.Data)
			} else {
				tunnelSession.close(1002, "Expected binary tunnel frame")
			}
			continue
		}
		if frame.IsBinary {
			s.handleBinaryFrame(ctx, sink, frame.Data)
			continue
		}
		s.handleTextFrame(ctx, sink, frame.Data)
	}
}

func (s *Server) handleBinaryFrame(ctx context.Context, sink frameSink, raw []byte) {
	if len(raw) > 0 && raw[0] == hostRouteOpcode {
		routeID, payload, ok := decodeHostRouteFrame(raw)
		if !ok {
			_ = sink.Close(websocket.StatusPolicyViolation, "Invalid host routing frame")
			return
		}
		s.handleHostRouteBinaryFrame(ctx, sink, routeID, payload)
		return
	}
	// A relay socket must complete authentication before it may move a single binary byte.
	if s.relayAuthIsPending(sink) {
		return
	}
	if len(raw) > 0 && terminal.IsFileTransferOpcode(terminal.Opcode(raw[0])) {
		fileFrame, err := terminal.DecodeFileFrame(raw)
		if err != nil {
			return
		}
		if response := s.receiveUploadFrame(fileFrame); response != nil {
			_ = s.sendSessionMsg(ctx, sink, "file.upload.response", response)
		}
		return
	}

	tf, err := terminal.DecodeFrame(raw)
	if err != nil {
		return
	}
	switch tf.Opcode {
	case terminal.OpcodeInput:
		sess := s.ensureTerminalSlot(tf.Slot, sink)
		if sess != nil {
			_ = sess.WriteInput(tf.Payload)
		}
	case terminal.OpcodeResize:
		rsz, err := terminal.DecodeResizePayload(tf.Payload)
		if err == nil {
			sess := s.ensureTerminalSlot(tf.Slot, sink)
			if sess != nil {
				_ = sess.Resize(uint16(rsz.Rows), uint16(rsz.Cols))
			}
		}
	}
	_ = ctx
}

func (s *Server) ensureTerminalSlot(slot uint8, sink frameSink) *terminal.Session {
	s.mu.Lock()
	sess, ok := s.terminals[slot]
	s.mu.Unlock()
	if ok {
		return sess
	}

	cwd, _ := os.Getwd()
	created, err := terminal.StartSession(terminal.StartOptions{
		ID:      fmt.Sprintf("term_%d", slot),
		Name:    fmt.Sprintf("Terminal %d", slot+1),
		Cwd:     cwd,
		Command: s.resolveTerminalCommand(""),
	})
	if err != nil {
		return nil
	}

	s.mu.Lock()
	if existing, ok := s.terminals[slot]; ok {
		s.mu.Unlock()
		_ = created.Close()
		return existing
	}
	s.terminals[slot] = created
	s.terminalSlotsByID[created.ID] = slot
	s.mu.Unlock()

	// The creator is a subscriber like any other; registering it means unsubscribe works for
	// the socket that opened the terminal too.
	unsubscribe, _ := created.Subscribe(func(ev terminal.OutputEvent) {
		outFrame := terminal.EncodeFrame(terminal.OpcodeOutput, slot, ev.Data)
		_ = sink.SendBinary(context.Background(), outFrame)
	})
	// This helper only knows the slot; the id map is the canonical key and may not have an
	// entry yet, so key the subscription by the session's own id.
	if !s.registerTerminalSubscription(sink, created.ID, unsubscribe) {
		unsubscribe()
	}
	return created
}

func (s *Server) handleTextFrame(ctx context.Context, sink frameSink, raw []byte) {
	var envelope struct {
		Type            string          `json:"type"`
		ConnectionID    string          `json:"connectionId"`
		ProtocolVersion int             `json:"protocolVersion"`
		AppVersion      string          `json:"appVersion"`
		Message         json.RawMessage `json:"message"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return
	}

	switch envelope.Type {
	case "ping":
		_ = sendJSON(ctx, sink, map[string]any{"type": "pong"})
	case "hello":
		s.handleHello(ctx, sink, raw)
	case "hello.proof":
		s.handleHelloProof(ctx, sink, raw)
	case "tunnel_hello":
		s.handleTunnelHello(ctx, sink, raw)
	case "session":
		if !s.sinkAdmitted(sink) {
			if s.relayAuthIsPending(sink) {
				_ = sink.Close(wsCloseRelayAuthRequired, "Password required")
			} else {
				_ = sink.Close(wsCloseInvalidHello, "Invalid hello")
			}
			return
		}
		// Node dispatches a session message without awaiting the handler (`void
		// this.dispatchSessionMessage(...)`), so one slow read never delays the frames queued
		// behind it. Handling them inline here made a send_agent_message wait ~950ms behind an
		// unrelated checkout_pr_status plus two provider snapshots, and the composer spends
		// that whole window with submit disabled.
		if sessionMessageNeedsOrder(envelope.Message) {
			// Node still registers these before the next frame is read (its handler runs
			// synchronously up to the first await). Binary transfer frames depend on it: an
			// upload's metadata frame must land before its first chunk.
			s.handleSessionMessage(ctx, sink, envelope.Message)
			return
		}
		if sessionMessageSerializes(envelope.Message) {
			// Enqueued inline so the queue sees the frames in arrival order, but run by the
			// queue's worker so a slow skills command still does not block the read loop.
			message := envelope.Message
			s.skillsQueue.enqueue(func() {
				s.handleSessionMessage(context.WithoutCancel(ctx), sink, message)
			})
			return
		}
		go func(ctx context.Context, raw json.RawMessage) {
			defer func() {
				if recovered := recover(); recovered != nil {
					fmt.Fprintf(os.Stderr, "session handler panicked: %v\n%s\n", recovered, debug.Stack())
				}
			}()
			// A disconnect must not abort a handler the client already committed to; Node keeps
			// running them too.
			s.handleSessionMessage(context.WithoutCancel(ctx), sink, raw)
		}(ctx, envelope.Message)
	}
}

// sessionMessageSerializes lists the messages that must be applied in arrival order but may block.
// The skills commands plan from a snapshot of the skills on disk and then copy and delete to match
// it, so two of them interleaved apply plans computed from each other's half-finished state — and
// a plain mutex would let whichever goroutine wins the race decide which selection survives.
func sessionMessageSerializes(raw json.RawMessage) bool {
	var head struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(raw, &head)
	return strings.HasPrefix(head.Type, "agent.skills.")
}

// sessionMessageNeedsOrder lists the messages that register socket-scoped state a following
// binary frame or subscription event depends on. They run inline; everything else is dispatched
// concurrently.
func sessionMessageNeedsOrder(raw json.RawMessage) bool {
	var head struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(raw, &head)
	switch head.Type {
	case
		// A preference change or revocation must not overtake registration.
		"register_push_token", "push.unregister.request",
		// Reserve workspace operations before reading the following Undo frame.
		"archive_workspace_request", "byspace_worktree_archive_request", "workspace.archive.undo.request", "workspace.recovery.restore.request",
		"file.upload.request",
		"create_terminal_request",
		"subscribe_terminal_request",
		"subscribe_terminals_request",
		"fs.file.subscribe.request",
		"subscribe_checkout_diff_request",
		"agent.timeline.set_subscription.request":
		return true
	}
	return false
}

func (s *Server) handleSessionMessage(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var base struct {
		Type      string `json:"type"`
		RequestID string `json:"requestId"`
	}
	if err := json.Unmarshal(raw, &base); err != nil {
		return
	}
	s.metrics.recordInbound(base.Type)
	handleStart := time.Now()
	defer func() { s.metrics.recordLatency(base.Type, time.Since(handleStart)) }()

	// Every request is authorized before it is dispatched. The table says which semantic
	// permission each operation needs; a connection that authenticated with a password but was
	// granted no permissions must not be able to drive agents or edit files just because it
	// reached the handler. Local connections hold everything, which is what keeps the app
	// working unchanged.
	// The auth proof is the one request that must work before permissions exist: it is what
	// creates them. Payload-dependent authorization runs before dispatch.
	if base.Type != "auth.password.submit.request" && !s.authorizationForSink(sink).AllowsRequest(base.Type, raw) {
		if base.Type == "network.tunnel.create_ticket.request" {
			_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
				"requestId": base.RequestID, "requestType": base.Type,
				"error": "Session is not authorized for " + base.Type, "code": "access_denied",
			})
			return
		}
		if strings.HasPrefix(base.Type, "hosts.") {
			_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
				"requestId": base.RequestID, "requestType": base.Type,
				"error": "Session is not authorized for " + base.Type, "code": "permission_denied",
			})
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "status", map[string]any{
			"status":    "error",
			"error":     "Permission denied for " + base.Type,
			"requestId": base.RequestID,
		})
		return
	}
	if ok, reason := s.sinkScopeAllows(sink, base.Type, raw); !ok {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": base.RequestID, "requestType": base.Type,
			"error": reason, "code": "access_denied",
		})
		return
	}

	switch base.Type {
	case "ping":
		var ping struct {
			RequestID        string `json:"requestId"`
			ConnectionSentAt int64  `json:"connectionSentAt"`
		}
		_ = json.Unmarshal(raw, &ping)
		now := time.Now().UnixMilli()
		_ = s.sendSessionMsg(ctx, sink, "pong", map[string]any{
			"requestId":        ping.RequestID,
			"connectionSentAt": ping.ConnectionSentAt,
			"serverReceivedAt": now,
			"serverSentAt":     now,
		})

	case "connection_heartbeat":
		// The heartbeat carries which terminal the user is looking at. Node clears that
		// terminal's attention here, and that is what makes the tab's badge disappear once it is
		// on screen; ignoring the message left a focused terminal flagged forever.
		var beat struct {
			AppVisible        bool    `json:"appVisible"`
			FocusedAgentID    *string `json:"focusedAgentId"`
			FocusedTerminalID *string `json:"focusedTerminalId"`
			LastActivityAt    string  `json:"lastActivityAt"`
		}
		if err := json.Unmarshal(raw, &beat); err != nil {
			return
		}
		s.recordConnectionPresence(sink, beat.AppVisible, beat.FocusedAgentID, beat.FocusedTerminalID, beat.LastActivityAt)
		if beat.AppVisible && beat.FocusedTerminalID != nil {
			if id := strings.TrimSpace(*beat.FocusedTerminalID); id != "" {
				s.clearTerminalAttention(id)
			}
		}
		return

	case "agent.timeline.set_subscription.request":
		var req struct {
			RequestID string   `json:"requestId"`
			AgentIDs  []string `json:"agentIds"`
		}
		_ = json.Unmarshal(raw, &req)
		ids := req.AgentIDs
		if ids == nil {
			ids = []string{}
		}
		view := make(map[string]bool, len(ids))
		for _, id := range ids {
			view[id] = true
		}
		s.mu.Lock()
		if _, connected := s.connections[sink]; connected {
			s.timelineViews[sink] = view
		}
		s.mu.Unlock()
		_ = s.sendSessionMsg(ctx, sink, "agent.timeline.set_subscription.response", map[string]any{
			"requestId": base.RequestID,
			"agentIds":  ids,
		})

	case "access.status.get.request":
		s.handleAccessStatusGet(ctx, sink, raw)
	case "access.policy.set.request":
		s.handleAccessPolicySet(ctx, sink, raw)
	case "access.accounts.list.request":
		s.handleAccessAccountsList(ctx, sink, raw)
	case "access.account.update.request":
		s.handleAccessAccountUpdate(ctx, sink, raw)
	case "access.account.avatar.set.request":
		s.handleAccessAccountAvatarSet(ctx, sink, raw)
	case "access.account.avatar.get.request":
		s.handleAccessAccountAvatarGet(ctx, sink, raw)
	case "access.account.revoke.request":
		s.handleAccessAccountRevoke(ctx, sink, raw)
	case "access.account.upsert_external.request":
		s.handleAccessUpsertExternal(ctx, sink, raw)
	case "access.credential.revoke.request":
		s.handleAccessCredentialRevoke(ctx, sink, raw)
	case "access.session.evict.request":
		s.handleAccessSessionEvict(ctx, sink, raw)
	case "access.session.set_scope.request":
		s.handleAccessSessionSetScope(ctx, sink, raw)
	case "access.invitation.create.request":
		s.handleAccessInvitationCreate(ctx, sink, raw)
	case "access.invitation.list.request":
		s.handleAccessInvitationList(ctx, sink, raw)
	case "access.invitation.revoke.request":
		s.handleAccessInvitationRevoke(ctx, sink, raw)

	case "hosts.list.request":
		s.handleHostsList(ctx, sink, raw)
	case "hosts.add.request":
		s.handleHostsAdd(ctx, sink, raw)
	case "hosts.update.request":
		s.handleHostsUpdate(ctx, sink, raw)
	case "hosts.remove.request":
		s.handleHostsRemove(ctx, sink, raw)
	case "hosts.route.open.request":
		s.handleHostsRouteOpen(ctx, sink, raw)
	case "hosts.route.frame.request":
		s.handleHostsRouteFrame(ctx, sink, raw)
	case "hosts.route.close.request":
		s.handleHostsRouteClose(ctx, sink, raw)
	case "hosts.link.open.request":
		s.handleHostsLinkOpen(ctx, sink, raw)
	case "hosts.link.ack.request":
		s.handleHostsLinkAck(ctx, sink, raw)

	case "network.tunnel.create_ticket.request":
		s.handleNetworkTunnelCreateTicket(ctx, sink, raw)
	case "tunnel.providers.list.request":
		s.handleTunnelProvidersList(ctx, sink, raw)
	case "tunnel.exposures.list.request":
		s.handleTunnelExposuresList(ctx, sink, raw)
	case "tunnel.exposure.open.request":
		s.handleTunnelExposureOpen(ctx, sink, raw)
	case "tunnel.exposure.close.request":
		s.handleTunnelExposureClose(ctx, sink, raw)
	case "daemon.clients.list.request":
		s.handleDaemonClientsList(ctx, sink, raw)

	case "daemon.auth.password.set.request":
		s.handleDaemonAuthPasswordSet(ctx, sink, raw)

	case "daemon.tailscale.set.request":
		s.handleDaemonTailscaleSet(ctx, sink, raw)

	case "mcp_server.get_status.request":
		s.handleMCPServerGetStatus(ctx, sink, raw)
	case "mcp_server.configure.request":
		s.handleMCPServerConfigure(ctx, sink, raw)
	case "mcp_server.access.list.request":
		s.handleMCPServerAccessList(ctx, sink, raw)
	case "mcp_server.tokens.create.request":
		s.handleMCPServerTokensCreate(ctx, sink, raw)
	case "mcp_server.credentials.revoke.request":
		s.handleMCPServerCredentialsRevoke(ctx, sink, raw)
	case "mcp_server.approvals.decide.request":
		s.handleMCPServerApprovalsDecide(ctx, sink, raw)
	case "mcp_server.approval_codes.create.request":
		s.handleMCPServerApprovalCodesCreate(ctx, sink, raw)

	case "daemon.get_status.request":
		var statusReq struct {
			RequestID        string `json:"requestId"`
			IncludeProviders *bool  `json:"includeProviders"`
			ForceRefresh     *bool  `json:"forceRefresh"`
		}
		_ = json.Unmarshal(raw, &statusReq)
		forceRefresh := statusReq.ForceRefresh != nil && *statusReq.ForceRefresh
		var statusProviders any = []providerAvailability{}
		if statusReq.IncludeProviders == nil || *statusReq.IncludeProviders {
			statusProviders = s.listProviderAvailability(ctx)
		}
		hostname, _ := os.Hostname()
		// The executable the daemon runs and the one an install replaces are the same file, so a
		// door that has to say whether it is that executable reads it from here.
		exe, _ := s.updateExecutablePath()
		var listenValue any
		if listen := strings.TrimSpace(s.listenAddr); listen != "" {
			listenValue = listen
		}
		tailscale, extraListeners := s.listenerStatusPayload(s.sinkLocalEndpoint(sink), forceRefresh)
		_ = s.sendSessionMsg(ctx, sink, "daemon.get_status.response", map[string]any{
			"requestId":      base.RequestID,
			"serverId":       s.serverID,
			"hostname":       hostname,
			"version":        s.version,
			"publicKeyB64":   s.pubKeyB64,
			"pid":            os.Getpid(),
			"nodePath":       exe,
			"listen":         listenValue,
			"tailscale":      tailscale,
			"extraListeners": extraListeners,
			"relayEndpoints": s.relayRuntimeEndpointStates(),
			"providers":      statusProviders,
		})

	case "get_daemon_config_request":
		configView, viewErr := s.loadDaemonConfigView()
		if viewErr != nil {
			_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
				"requestId": base.RequestID, "requestType": base.Type,
				"error": viewErr.Error(), "code": "daemon_config_invalid",
			})
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "get_daemon_config_response", map[string]any{
			"requestId": base.RequestID,
			"config":    configView,
		})

	case "list_available_providers_request":
		now := time.Now().UTC().Format(time.RFC3339Nano)
		_ = s.sendSessionMsg(ctx, sink, "list_available_providers_response", map[string]any{
			"requestId": base.RequestID,
			"fetchedAt": now,
			"error":     nil,
			"providers": s.listProviderAvailability(ctx),
		})

	case "get_providers_snapshot_request":
		var req struct {
			RequestID   string `json:"requestId"`
			Cwd         string `json:"cwd"`
			IfNoneMatch string `json:"ifNoneMatch"`
		}
		_ = json.Unmarshal(raw, &req)
		// Serve from the in-memory catalog. Building one runs every provider CLI to learn whether it
		// is available, which took long enough that the app could submit a form before it knew the
		// selected provider — the snapshot has to be a read, not a probe.
		catalog := s.providerCatalogOrBuild(req.Cwd)
		// The hash covers the entries alone. Comparing `ifNoneMatch` against a tag built from the
		// daemon identity reported "not modified" after a providers edit, so a removed provider
		// stayed visible in the sheet until something else invalidated it.
		notModified := req.IfNoneMatch != "" && req.IfNoneMatch == catalog.hash
		_ = s.sendSessionMsg(ctx, sink, "get_providers_snapshot_response", catalog.payload(base.RequestID, req.Cwd, notModified))

	case "refresh_providers_snapshot_request":
		// `cwd` scopes the probe — a provider's model list can depend on the project — and
		// `providers` narrows it to the cards the user touched, so refreshing one does not re-probe
		// every provider. Both are optional: an empty request refreshes everything.
		var refreshReq struct {
			RequestID string   `json:"requestId"`
			Cwd       string   `json:"cwd"`
			Providers []string `json:"providers"`
		}
		_ = json.Unmarshal(raw, &refreshReq)

		s.mu.Lock()
		s.cachedPiModels = nil
		if strings.TrimSpace(refreshReq.Cwd) != "" {
			s.cachedPiModelsCwd = refreshReq.Cwd
		}
		s.mu.Unlock()
		// A targeted refresh must not trigger discovery for providers outside the request.
		// The cache merge retains every untouched provider and keeps prior usable metadata
		// for a provider whose new probe fails.
		s.invalidateProviderAvailability(refreshReq.Providers)
		s.notifyProviderCatalogRefresh()
		s.pushProviderSnapshot(ctx, s.store.LoadDaemonConfig(), refreshReq.Providers, refreshReq.Cwd)
		_ = s.sendSessionMsg(ctx, sink, "refresh_providers_snapshot_response", map[string]any{
			"requestId":    base.RequestID,
			"acknowledged": true,
		})

	case "list_provider_models_request":
		var req struct {
			RequestID string `json:"requestId"`
			Provider  string `json:"provider"`
			// cwd scopes the probe: a project can carry repo-local provider config, so the same
			// provider exposes different models in different checkouts.
			Cwd string `json:"cwd"`
		}
		_ = json.Unmarshal(raw, &req)
		prov := strings.TrimSpace(req.Provider)
		if prov == "" {
			prov = "pi"
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		// Only saved provider configuration may choose launches or commands. The wire schema has no
		// draft field here; accepting one let workspace.read callers spawn arbitrary commands while
		// probing a draft provider.
		models := s.providerModels(ctx, prov, expandUserPath(req.Cwd), s.providerConfigFor(prov))
		_ = s.sendSessionMsg(ctx, sink, "list_provider_models_response", map[string]any{
			"requestId": base.RequestID,
			"provider":  prov,
			"models":    models,
			"error":     nil,
			"fetchedAt": now,
		})

	case "list_provider_modes_request":
		var req struct {
			RequestID string `json:"requestId"`
			Provider  string `json:"provider"`
			// Same reason as models: modes can depend on the checkout.
			Cwd string `json:"cwd"`
		}
		_ = json.Unmarshal(raw, &req)
		prov := strings.TrimSpace(req.Provider)
		if prov == "" {
			prov = "pi"
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		// A configured provider inherits its base's modes: `GetProviderSpec` only knows the six
		// built-ins, so a profile extending claude would otherwise expose the generic ACP mode set.
		modes, modeErr := s.readyProviderModes(ctx, prov, expandUserPath(req.Cwd))
		var modeError any
		if modeErr != nil {
			modeError = modeErr.Error()
		}
		payload := map[string]any{
			"requestId": base.RequestID,
			"provider":  prov,
			"error":     modeError,
			"fetchedAt": now,
		}
		if modeErr == nil {
			payload = map[string]any{
				"requestId": base.RequestID,
				"provider":  prov,
				"error":     modeError,
				"fetchedAt": now,
				"modes":     providerModePayloads(modes),
			}
		}
		_ = s.sendSessionMsg(ctx, sink, "list_provider_modes_response", payload)

	case "list_provider_features_request":
		var req struct {
			RequestID string `json:"requestId"`
			Provider  string `json:"provider"`
			// DraftConfig describes a provider the user is configuring but has not saved; its
			// features must come from the draft rather than from an entry that does not exist yet.
			DraftConfig map[string]any `json:"draftConfig"`
		}
		_ = json.Unmarshal(raw, &req)
		// The provider comes from the draft as often as from the top level: the composer asks for the
		// features of whatever provider the form currently shows, and that draft need not be saved yet.
		prov := strings.TrimSpace(req.Provider)
		if draftProvider, ok := req.DraftConfig["provider"].(string); ok && strings.TrimSpace(draftProvider) != "" {
			prov = strings.TrimSpace(draftProvider)
		}
		if prov == "" {
			prov = "pi"
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		// A configured provider inherits its base's features, so resolve the spec through the config:
		// `GetProviderSpec` only knows the four built-ins and would report an empty list, which makes
		// the client drop every featureValue a profile carried.
		// The saved entry supplies `extends`, which decides which base the features come from; the
		// draft only names the selection on screen and must not erase it.
		providerCfg := mergeProviderConfig(s.providerConfigFor(prov), req.DraftConfig)
		spec := providers.ResolveProviderSpecWithConfig(prov, providerCfg)
		modelID := draftModelFromConfig(req.DraftConfig)
		cwd := expandUserPath(draftString(req.DraftConfig, "cwd"))
		options, optionsErr := providers.EffectiveProviderOptions(prov, providerCfg, draftMap(req.DraftConfig, "providerOptions"))
		features := providers.ProviderFeaturesForModelSpec(spec, prov, modelID, s.providerModelsFromCatalog(prov, cwd))
		if optionsErr == nil && spec.Protocol == "acp" {
			probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			catalog := s.discoveredProviderCatalog(probeCtx, prov, cwd)
			cancel()
			features = append(features, catalog.Features...)
		}
		var featureError any
		if optionsErr != nil {
			featureError = optionsErr.Error()
			features = nil
		} else {
			values := providers.EffectiveProviderFeatureValues(spec, options, featureValuesOfDraft(req.DraftConfig), draftMap(req.DraftConfig, "providerOptions"))
			features = providers.FeaturesWithValues(features, values)
		}
		payload := map[string]any{
			"requestId": base.RequestID,
			"provider":  prov,
			"error":     featureError,
			"fetchedAt": now,
		}
		// features is optional (not nullable) in ListProviderFeaturesResponseMessageSchema:
		// emitting null fails validation, so omit it when the provider has no inventory,
		// including option-rejection errors, while preserving an explicit empty array.
		if features != nil {
			payload["features"] = features
		}
		_ = s.sendSessionMsg(ctx, sink, "list_provider_features_response", payload)

	case "file_explorer_request":
		s.handleFileExplorer(ctx, sink, raw)

	case "fs.file.subscribe.request":
		s.handleFileSubscribe(ctx, sink, raw)

	case "fs.file.unsubscribe.request":
		s.handleFileUnsubscribe(ctx, sink, raw)

	case "fs.file.write.request":
		s.handleFileWrite(ctx, sink, raw)

	case "fs.entry.create.request":
		s.handleFileEntryCreate(ctx, sink, raw)

	case "fs.entry.rename.request":
		s.handleFileEntryRename(ctx, sink, raw)

	case "fs.entry.delete.request":
		s.handleFileEntryDelete(ctx, sink, raw)

	case "checkout_status_request":
		s.handleCheckoutStatus(ctx, sink, raw)

	case "checkout.commits.list.request":
		s.handleCheckoutCommitsList(ctx, sink, raw)

	case "checkout.worktrees.list.request":
		s.handleCheckoutWorktreesList(ctx, sink, raw)

	case "fetch_recent_provider_sessions_request":
		s.handleFetchRecentProviderSessions(ctx, sink, raw)

	case "import_agent_request", "resume_agent_request":
		s.handleImportAgent(ctx, sink, raw)

	case "create_terminal_request":
		s.handleCreateTerminal(ctx, sink, raw)

	case "list_terminals_request":
		s.handleListTerminals(ctx, sink, raw)

	case "subscribe_terminal_request":
		s.handleSubscribeTerminal(ctx, sink, raw)

	case "terminal.shell.detect.request":
		// Discover every usable shell, not just $SHELL: the picker exists so a user can switch,
		// and returning one entry made it look like only one shell was installed.
		configured := s.configuredTerminalDefaultShell()
		detected := terminal.DetectInstalledShells()
		shellList := make([]map[string]any, 0, len(detected))
		for _, sh := range detected {
			shellList = append(shellList, map[string]any{
				"path":      sh.Path,
				"name":      sh.Name,
				"source":    sh.Source,
				"isDefault": sh.IsDefault,
			})
		}
		shellDetectPayload := map[string]any{
			"requestId":       base.RequestID,
			"shells":          shellList,
			"resolvedDefault": terminal.ResolveDefaultShell(""),
			"error":           nil,
		}
		// `configured` is the explicit daemon.terminalDefaultShell; absent in auto mode.
		if configured != "" {
			shellDetectPayload["configured"] = configured
		}
		_ = s.sendSessionMsg(ctx, sink, "terminal.shell.detect.response", shellDetectPayload)

	case "project.list.request":
		s.handleProjectList(ctx, sink, raw)

	case "fetch_workspaces_request":
		s.handleFetchWorkspaces(ctx, sink, raw)

	case "workspace.create.request":
		s.handleWorkspaceCreate(ctx, sink, raw)

	case "fetch_agents_request", "fetch_agent_history_request":
		s.handleFetchAgents(ctx, sink, base.Type, raw)

	case "fetch_agent_request":
		var req struct {
			IncludeInputs bool   `json:"includeInputs"`
			RequestID     string `json:"requestId"`
			AgentID       string `json:"agentId"`
		}
		_ = json.Unmarshal(raw, &req)
		agentPayload := s.getAgentPayload(req.AgentID)
		turn := s.currentTurn(req.AgentID)
		var projectPlacement any
		if rec, _ := s.store.GetAgent(req.AgentID); rec != nil {
			projectPlacement = s.buildProjectPlacementForRecord(*rec)
		}
		result := map[string]any{
			"requestId": req.RequestID,
			"agent":     agentPayload,
			"turnId":    turn.id,
			"state":     turn.state,
			"project":   projectPlacement,
			"error":     nil,
		}
		if req.IncludeInputs && agentPayload != nil {
			inputs, err := s.recentAgentInputs(req.AgentID)
			if err != nil {
				result["error"] = err.Error()
			} else {
				result["recentInputs"] = inputs
			}
		}
		_ = s.sendSessionMsg(ctx, sink, "fetch_agent_response", result)

	case "create_agent_request":
		s.handleCreateAgent(ctx, sink, raw)

	case "agent.message.get_delivery.request":
		s.handleMessageDelivery(ctx, sink, raw)
	case "send_agent_message_request":
		s.handleSendAgentMessage(ctx, sink, raw)

	case "fetch_agent_timeline_request":
		s.handleFetchAgentTimeline(ctx, sink, raw)

	case "wait_for_finish_request":
		s.handleWaitForFinish(ctx, sink, raw)

	case "cancel_agent_request":
		var req struct {
			RequestID string `json:"requestId"`
			AgentID   string `json:"agentId"`
		}
		_ = json.Unmarshal(raw, &req)
		s.mu.Lock()
		mp := s.agents[req.AgentID]
		s.mu.Unlock()
		var cancelError any
		if mp != nil && mp.session != nil {
			change, err := s.beginTurnTransition(ctx, mp, false)
			if err != nil {
				cancelError = err.Error()
			} else {
				defer mp.transition.CompareAndSwap(change, nil)
			}
		}
		// buildAgentSnapshotPayload takes s.mu itself, so it must be called with the lock
		// released — calling it inside this block deadlocks the request handler.
		s.mu.Lock()
		var snapshotRecord *store.AgentRecord
		if mp2 := s.agents[req.AgentID]; mp2 != nil {
			rec := mp2.recordSnapshot()
			snapshotRecord = &rec
		}
		s.mu.Unlock()
		var agentSnapshot any
		if snapshotRecord != nil {
			agentSnapshot = s.buildAgentSnapshotPayload(*snapshotRecord)
		}
		_ = s.sendSessionMsg(ctx, sink, "cancel_agent_response", map[string]any{
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"agent":     agentSnapshot,
			"error":     cancelError,
		})
		if cancelError != nil {
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "status", map[string]any{
			"status":    "agent_cancelled",
			"agentId":   req.AgentID,
			"requestId": req.RequestID,
		})

	case "set_agent_model_request":
		s.handleSetAgentModel(ctx, sink, raw)

	case "set_agent_thinking_request":
		s.handleSetAgentThinking(ctx, sink, raw)

	case "set_agent_mode_request":
		s.handleSetAgentMode(ctx, sink, raw)

	case "agent.profile.list.request":
		s.handleAgentProfileList(ctx, sink, raw)

	case "agent.handoff.resolve.request":
		s.handleResolveHandoff(ctx, sink, raw)

	case "agent.config.apply.request":
		s.handleAgentConfigApply(ctx, sink, raw)

	case "delete_agent_request":
		s.handleDeleteAgent(ctx, sink, raw)

	case "archive_agent_request":
		s.handleArchiveAgent(ctx, sink, raw)

	case "update_agent_request":
		s.handleUpdateAgent(ctx, sink, raw)

	case "list_commands_request":
		s.handleListCommands(ctx, sink, raw)

	case "create_byspace_worktree_request":
		s.handleCreateBySpaceWorktree(ctx, sink, raw)

	case "byspace_worktree_list_request":
		s.handleBySpaceWorktreeList(ctx, sink, raw)

	case "subscribe_checkout_diff_request":
		s.handleSubscribeCheckoutDiff(ctx, sink, raw)

	case "checkout_commit_request":
		s.handleCheckoutCommit(ctx, sink, raw)
		s.notePRStatusCheckoutChanged(requestCwd(raw))

	case "checkout.discard_changes.request":
		s.handleCheckoutDiscardChanges(ctx, sink, raw)

	case "schedule/create",
		"schedule/list",
		"schedule/inspect",
		"schedule/logs",
		"schedule/pause",
		"schedule/resume",
		"schedule/delete",
		"schedule/run-once",
		"schedule/update":
		s.handleScheduleMessage(ctx, sink, base.Type, raw)

	case "agent.permission.respond.request":
		s.handleAgentPermissionResponse(ctx, sink, raw)

	case "provider.installation.inspect.request", "provider.installation.check.request", "provider.installation.update.request", "provider.installation.get_update.request", "provider.installation.cancel_update.request":
		s.handleProviderInstallation(ctx, sink, raw)

	case "provider.usage.list.request":
		var usageRequest struct {
			SourceID string `json:"sourceId"`
			Refresh  bool   `json:"refresh"`
		}
		if err := json.Unmarshal(raw, &usageRequest); err != nil {
			return
		}
		// Refresh is always scoped. An unscoped read must never start every provider.
		refresh := usageRequest.Refresh && usageRequest.SourceID != ""
		_ = s.sendSessionMsg(ctx, sink, "provider.usage.list.response", map[string]any{
			"requestId": base.RequestID,
			"fetchedAt": time.Now().UTC().Format(time.RFC3339Nano),
			"providers": s.providerAccountUsage(ctx, usageRequest.SourceID, refresh),
		})

	case "provider.acp.get_onboarding_prompt.request":
		s.handleACPOnboardingPrompt(ctx, sink, base.RequestID)

	case "mcp_hub.config.get.request":
		s.handleMCPHubConfigGet(ctx, sink, base.RequestID)

	case "mcp_hub.config.set.request":
		s.handleMCPHubConfigSet(ctx, sink, base.RequestID, raw)

	case "agent.pi.manage_background_terminal.request":
		s.handlePiManageBackgroundTerminal(ctx, sink, raw)

	case "agent.provider_subagents.list.request":
		s.handleProviderSubagentsList(ctx, sink, raw)

	case "agent.provider_subagents.timeline.get.request":
		s.handleProviderSubagentTimeline(ctx, sink, raw)

	case "daemon.get_pairing_offer.request":
		s.handleGetPairingOffer(ctx, sink, raw)

	case "register_push_token", "push.unregister.request":
		s.handlePushSubscription(ctx, sink, raw, base.Type == "push.unregister.request")

	case "diagnostics.request":
		s.handleDiagnostics(ctx, sink, raw)

	case "project.directory.list.request":
		s.handleProjectDirectoryList(ctx, sink, raw)
	case "project.add.request":
		s.handleProjectAdd(ctx, sink, raw)

	case "project.create_directory.request":
		s.handleProjectCreateDirectory(ctx, sink, raw)

	case "project.rename.request":
		s.handleProjectRename(ctx, sink, raw)

	case "project.remove.request":
		s.handleProjectRemove(ctx, sink, raw)

	case "project.icon.set.request", "project.icon.get.request":
		s.handleProjectIcon(ctx, sink, base.Type, raw)

	case "open_project_request":
		s.handleOpenProject(ctx, sink, raw)

	case "directory_suggestions_request":
		s.handleDirectorySuggestions(ctx, sink, raw)

	case "archive_workspace_request", "byspace_worktree_archive_request", "workspace.archive.undo.request", "workspace.recovery.restore.request":
		if !s.registerBackgroundGoroutine() {
			return
		}
		run := s.handleWorkspaceMutation(s.backgroundContext(), sink, base.Type, raw)
		go func() {
			defer s.bgWg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					slog.Error("workspace operation panicked", "error", recovered, "stack", string(debug.Stack()))
				}
			}()
			run()
		}()

	case "workspace.pin.set.request":
		s.handleWorkspacePinSet(ctx, sink, raw)

	case "workspace.clear_attention.request", "workspace.mark_unread.request":
		s.handleWorkspaceAttention(ctx, sink, base.Type, raw)

	case "workspace.label.list.request",
		"workspace.label.assignment.set.request",
		"workspace.label.update.request",
		"workspace.label.delete.request",
		"workspace.label.delete.inspect.request":
		s.handleWorkspaceLabels(ctx, sink, base.Type, raw)

	case "workspace.setup.run.request", "workspace_setup_status_request":
		s.handleWorkspaceSetupProject(ctx, sink, base.Type, raw)

	case "workspace.recovery.inspect.request":
		s.handleWorkspaceRecoveryInspect(ctx, sink, raw)

	case "read_project_config_request", "write_project_config_request":
		s.handleProjectConfig(ctx, sink, base.Type, raw)

	// The flat name `start_workspace_script_request` is still sent by the client's startWorkspaceScript
	// method (the response carries terminalId); the dotted names are the status-bearing variants.
	// All reach the same handler.
	case "start_workspace_script_request",
		"workspace.script.list.request",
		"workspace.script.start.request",
		"workspace.script.stop.request",
		"workspace.script.tunnel.open.request",
		"workspace.script.tunnel.close.request":
		s.handleWorkspaceScripts(ctx, sink, base.Type, raw)

	case "fs.entry.duplicate.request", "file_download_token_request", "file.upload.request":
		s.handleFileExtraOps(ctx, sink, base.Type, raw)

	case "unsubscribe_checkout_diff_request",
		"checkout.refresh.request",
		"checkout.commits.file_diff.request",
		"validate_branch_request",
		"branch_suggestions_request",
		"checkout_switch_branch_request",
		"checkout.rename_branch.request",
		"checkout_push_request",
		"checkout_pull_request",
		"checkout_merge_request",
		"checkout_merge_from_base_request",
		"stash_list_request",
		"stash_save_request",
		"stash_pop_request":
		s.handleGitParityOps(ctx, sink, base.Type, raw)
		switch base.Type {
		case "checkout_switch_branch_request", "checkout.rename_branch.request", "checkout_push_request",
			"checkout_pull_request", "checkout_merge_request", "checkout_merge_from_base_request", "checkout.refresh.request":
			s.notePRStatusCheckoutChanged(requestCwd(raw))
		}

	case "checkout_pr_status_request",
		"checkout_pr_create_request",
		"checkout_pr_merge_request",
		"pull_request_timeline_request",
		"checkout.forge.set_auto_merge.request",
		"checkout.forge.get_check_details.request",
		"forge.search.request",
		"workspace.github.search_repositories.request",
		"project.github.clone.request":
		s.handleForgeParityOps(ctx, sink, base.Type, raw)
		switch base.Type {
		case "checkout_pr_create_request", "checkout_pr_merge_request",
			"checkout.forge.set_auto_merge.request":
			s.notePRStatusCheckoutChanged(requestCwd(raw))
		}

	case "subscribe_terminals_request",
		"unsubscribe_terminals_request",
		"unsubscribe_terminal_request",
		"terminal_input",
		"kill_terminal_request",
		"capture_terminal_request",
		"terminal.rename.request":
		s.handleTerminalParityOps(ctx, sink, base.Type, raw)

	case "clear_agent_attention",
		"refresh_agent_request",
		"close_items_request",
		"agent.detach.request",
		"agent.rewind.request",
		"agent.fork_context.request",
		"agent.timeline.list_prompts.request",
		"set_agent_feature_request":
		s.handleAgentParityOps(ctx, sink, base.Type, raw)

	case "agent.skills.get_status.request",
		"agent.skills.reconcile.request",
		"agent.skills.uninstall.request",
		"agent.skills.save_selection.request",
		"provider_diagnostic_request",
		"set_daemon_config_request",
		"daemon.config.reload.request",
		"daemon.update.get_state.request",
		"daemon.update.check.request",
		"daemon.update.check_and_install.request",
		"daemon.update.install.request",
		"restart_server_request",
		"shutdown_server_request":
		s.handleSystemParityOps(ctx, sink, base.Type, raw)
	case "chief.get_status.request":
		s.handleChiefGetStatus(ctx, sink, raw)
	case "chief.trigger.request":
		s.handleChiefTrigger(ctx, sink, raw)
	case "chief.inbox.ack.request":
		s.handleChiefInboxAck(ctx, sink, raw)
	case "chief.inbox.list.request":
		s.handleChiefInboxList(ctx, sink, raw)
	case "chief.inventory.list.request":
		s.handleChiefInventoryList(ctx, sink, raw)
	case "chief.session.list.request":
		s.handleChiefSessionList(ctx, sink, raw)
	case "chief.session.manage.request":
		s.handleChiefSessionManage(ctx, sink, raw)
	}
}

func (s *Server) handleProjectList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	projects, _ := s.store.ListProjects()
	checker := s.scopeCheckerForSink(sink)
	descriptors := make([]map[string]any, 0, len(projects))
	for _, p := range projects {
		if p.ArchivedAt != nil {
			continue
		}
		if checker != nil && !checker.allowsProject(p.ProjectID) {
			continue
		}
		descriptors = append(descriptors, s.projectDescriptor(p))
	}
	var requestID string
	if len(raw) > 0 {
		var req struct {
			RequestID string `json:"requestId"`
		}
		_ = json.Unmarshal(raw, &req)
		requestID = req.RequestID
	}

	// The client's cursor decides whether this is a snapshot or a delta. Without reading it every
	// poll is a snapshot, so the client replaces its whole project table and can never be told a
	// project was removed.
	cursor, hasCursor := parseSyncCursor(raw, "sync")
	entries, meta := s.directory.SynchronizeProjects(descriptors, cursor, hasCursor)
	if hasCursor {
		s.markDirectorySyncSink(sink)
	}
	_ = s.sendSessionMsg(ctx, sink, "project.list.response", map[string]any{
		"requestId": requestID,
		"projects":  entries,
		"sync":      syncFromMetadata(meta),
	})
}

func (s *Server) handleFetchWorkspaces(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		// The list is searchable, sortable and pageable; ignoring these made the sidebar ignore
		// its own search box and always render the full list in storage order.
		Filter    *workspaceFilter   `json:"filter"`
		Sort      []workspaceSortKey `json:"sort"`
		Page      *workspacePage     `json:"page"`
		Subscribe *struct {
			SubscriptionID string `json:"subscriptionId"`
		} `json:"subscribe"`
	}
	_ = json.Unmarshal(raw, &req)

	// A sequenced read describes the whole directory, so a filter would ask for a subset of it and
	// then stamp a cursor that claims to cover everything. Node rejects the combination rather than
	// answering a cursor that silently skips rows.
	cursor, sequenced := parseSyncCursor(raw, "sync")
	if sequenced && req.Filter != nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId":   req.RequestID,
			"requestType": "fetch_workspaces_request",
			"error":       "Sequenced workspace directory reads do not support filters.",
			"code":        "invalid_request",
		})
		return
	}

	// The aggregate is derived from agent records that outlive any single broadcast, so a
	// listing cannot rely on the last agent_update having refreshed it.
	s.refreshWorkspaceStatusBuckets()

	projects, _ := s.store.ListProjects()
	workspaces, _ := s.store.ListWorkspaces()
	checker := s.scopeCheckerForSink(sink)

	prjByID := make(map[string]store.ProjectRecord, len(projects))
	wsCountByPrj := make(map[string]int)
	for _, p := range projects {
		prjByID[p.ProjectID] = p
	}

	entries := make([]map[string]any, 0, len(workspaces))
	for _, ws := range workspaces {
		if ws.ArchivedAt != nil {
			continue
		}
		prj, ok := prjByID[ws.ProjectID]
		if !ok || prj.ArchivedAt != nil {
			continue
		}
		if checker != nil && !checker.allowsWorkspace(ws.WorkspaceID) {
			continue
		}
		wsCountByPrj[ws.ProjectID]++
		entries = append(entries, s.workspaceDescriptor(ws, prj))
	}

	entries = filterSortPageWorkspaces(entries, req.Filter, req.Sort, req.Page)

	// A sequenced read answers for the workspace table only; the project table has its own
	// sequence, so re-sending empty projects here would claim they belong to this cursor.
	emptyProjects := make([]map[string]any, 0)
	if !sequenced {
		for _, p := range projects {
			if p.ArchivedAt == nil && wsCountByPrj[p.ProjectID] == 0 {
				if checker != nil && !checker.allowsProject(p.ProjectID) {
					continue
				}
				emptyProjects = append(emptyProjects, s.projectDescriptor(p))
			}
		}
	}

	entries, meta := s.directory.SynchronizeWorkspaces(entries, cursor, sequenced)
	if sequenced {
		s.markDirectorySyncSink(sink)
	}

	payload := map[string]any{
		"requestId":     req.RequestID,
		"entries":       entries,
		"emptyProjects": emptyProjects,
		"pageInfo": map[string]any{
			"nextCursor": nil,
			"prevCursor": nil,
			"hasMore":    false,
		},
		"sync": syncFromMetadata(meta),
	}
	if req.Subscribe != nil && req.Subscribe.SubscriptionID != "" {
		payload["subscriptionId"] = req.Subscribe.SubscriptionID
	}
	_ = s.sendSessionMsg(ctx, sink, "fetch_workspaces_response", payload)
}

func (s *Server) handleWorkspaceCreate(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		// Cwd is what the CLI sends; Source.Path is what the web client sends. Both name the directory to
		// open, and reading only one of them silently opened the daemon's own working directory instead —
		// the workspace appeared, just in the wrong place, with the requested path dropped.
		Cwd               string `json:"cwd"`
		FirstAgentContext any    `json:"firstAgentContext"`
		Source            struct {
			Kind string `json:"kind"`
			Path string `json:"path"`
			// Cwd is the worktree source's checkout directory: the repo the worktree is cut from. It and
			// projectId are alternatives — a caller that already holds the directory does not have to
			// name the project, and requiring one made every cwd-only request fail.
			Cwd string `json:"cwd"`
			// A worktree source names a project and a branch instead of a directory: the directory does not exist
			// yet, it is what this call creates. Requiring a path for every kind made every worktree-source
			// request fail with "needs a directory".
			ProjectID    string `json:"projectId"`
			BaseBranch   string `json:"baseBranch"`
			BranchName   string `json:"branchName"`
			WorktreeSlug string `json:"worktreeSlug"`
			Action       string `json:"action"`
			// RefName is the branch the user picked in the starting-ref picker: the base for
			// `branch-off`, or the branch to check out for `checkout`. Dropping it sent every worktree
			// creation to the default branch, so picking "dev" produced a worktree off "main".
			RefName string `json:"refName"`
			// CheckoutSource names a change request to check out.
			CheckoutSource *sourceCheckoutSource `json:"checkoutSource"`
		} `json:"source"`
		Title      *string        `json:"title"`
		Metadata   map[string]any `json:"metadata"`
		Background *bool          `json:"background"`
	}
	_ = json.Unmarshal(raw, &req)
	var title *string
	if req.Title != nil {
		trimmed := strings.TrimSpace(*req.Title)
		if trimmed == "" {
			_ = s.sendSessionMsg(ctx, sink, "workspace.create.response", map[string]any{
				"requestId": req.RequestID, "workspace": nil, "setupTerminalId": nil,
				"error": "title cannot be empty",
			})
			return
		}
		title = &trimmed
	}
	var initialMetadata map[string]any
	if req.Metadata != nil {
		parsed, metadataErr := mcpWorkspaceMetadataPatch(req.Metadata)
		if metadataErr != nil {
			_ = s.sendSessionMsg(ctx, sink, "workspace.create.response", map[string]any{
				"requestId": req.RequestID, "workspace": nil, "setupTerminalId": nil,
				"error": metadataErr.Error(),
			})
			return
		}
		initialMetadata = mcpApplyMetadataPatch(nil, parsed)
	}
	background := req.Background != nil && *req.Background

	// A worktree source resolves its cwd from the request or from the project it names.
	if strings.TrimSpace(req.Source.Kind) == "worktree" {
		projectRoot := firstNonEmptyTrimmed(req.Source.Cwd, s.projectRootByID(req.Source.ProjectID))
		if projectRoot == "" {
			errorMessage := "cwd or projectId is required for a worktree-backed workspace"
			if trimmed := strings.TrimSpace(req.Source.ProjectID); trimmed != "" {
				errorMessage = "Project not found: " + trimmed
			}
			_ = s.sendSessionMsg(ctx, sink, "workspace.create.response", map[string]any{
				"requestId":       req.RequestID,
				"workspace":       nil,
				"setupTerminalId": nil,
				"error":           errorMessage,
				"errorCode":       "source_required",
			})
			return
		}
		s.handleWorkspaceCreateFromWorktree(ctx, sink, req.RequestID, projectRoot, req.Source.ProjectID, worktreeSourceIntentInput(req.Source.Action, req.Source.RefName,
			req.Source.BaseBranch, req.Source.BranchName, req.Source.WorktreeSlug,
			req.Source.CheckoutSource), req.FirstAgentContext, title, initialMetadata, background)
		return
	}

	cwd := firstNonEmptyTrimmed(req.Source.Path, req.Cwd)
	if cwd == "" {
		_ = s.sendSessionMsg(ctx, sink, "workspace.create.response", map[string]any{
			"requestId":       req.RequestID,
			"workspace":       nil,
			"setupTerminalId": nil,
			"error":           "workspace.create needs a directory",
		})
		return
	}
	prj, ws, err := s.createWorkspaceForDirectory(cwd, req.Source.ProjectID)
	if err != nil {
		resp := map[string]any{
			"requestId":       req.RequestID,
			"workspace":       nil,
			"setupTerminalId": nil,
			"error":           err.Error(),
		}
		var conflict *store.WorkspaceConflictError
		if errors.As(err, &conflict) {
			resp["errorCode"] = conflict.Code
			if conflict.ExistingWorkspaceID != "" {
				resp["existingWorkspaceId"] = conflict.ExistingWorkspaceID
			}
		}
		_ = s.sendSessionMsg(ctx, sink, "workspace.create.response", resp)
		return
	}
	s.adoptWorktreePlacement(ctx, &ws)
	if title != nil {
		ws.Title = title
	}
	if initialMetadata != nil {
		ws.Metadata = initialMetadata
	}
	if background {
		ws.Background = true
	}
	if title != nil || initialMetadata != nil || background {
		if upsertErr := s.store.UpsertWorkspace(ws); upsertErr != nil {
			_ = s.sendSessionMsg(ctx, sink, "workspace.create.response", map[string]any{
				"requestId": req.RequestID, "workspace": nil, "setupTerminalId": nil,
				"error": upsertErr.Error(),
			})
			return
		}
	}
	// Setup only runs for worktrees BySpace creates (a fresh checkout has no node_modules —
	// see the worktree create paths). A directory the user points at is already set up, and
	// re-running `worktree.setup` there would e.g. wipe node_modules; the Setup panel's run
	// action stays available for a deliberate run.
	setupSkippedReason := any("no setup commands configured")
	if len(workspace.ReadSetupCommands(ws.Cwd)) > 0 {
		setupSkippedReason = "local directory: setup runs only for BySpace-created worktrees"
	}

	if req.FirstAgentContext != nil {
		s.markPendingInitialAgent(ws.WorkspaceID)
	}
	respPayload := map[string]any{
		"requestId":       req.RequestID,
		"workspace":       s.workspaceDescriptor(ws, prj),
		"setupTerminalId": nil,
		"error":           nil,
	}
	// Optional-not-nullable: add only when it carries a value.
	if setupSkippedReason != nil {
		respPayload["setupSkippedReason"] = setupSkippedReason
	}
	// The workspace row is only renderable once its project is known, and this request may have
	// just created that project.
	s.announceProject(prj)
	s.broadcastWorkspaceUpsertStatus(ws, prj, createdWorkspaceStatusOverride(req.FirstAgentContext))
	s.broadcastCheckoutStatusUpdate(ctx, ws.Cwd)
	if req.FirstAgentContext != nil {
		respPayload["firstAgentContext"] = req.FirstAgentContext
	}
	_ = s.sendSessionMsg(ctx, sink, "workspace.create.response", respPayload)
}

func (s *Server) handleFetchAgents(ctx context.Context, sink frameSink, reqType string, raw json.RawMessage) {
	var req struct {
		RequestID   string `json:"requestId"`
		SearchQuery string `json:"searchQuery"`
		Search      string `json:"search"`
		Scope       string `json:"scope"`
		Page        *struct {
			Limit  int    `json:"limit"`
			Cursor string `json:"cursor"`
		} `json:"page"`
		Filter map[string]any `json:"filter"`
		// `sort` is an array of {key, direction} in the protocol; a bare string is also accepted.
		SortKeys []struct {
			Key       string `json:"key"`
			Direction string `json:"direction"`
		} `json:"sort"`
		Sort      string `json:"sortString"`
		Limit     int    `json:"limit"`
		Cursor    string `json:"cursor"`
		Subscribe *struct {
			SubscriptionID string `json:"subscriptionId"`
		} `json:"subscribe"`
		// Sync carries the client's cursor for the agent directory. Without reading it every poll
		// is a snapshot, so the client re-renders the whole list instead of applying a delta.
		Sync *struct {
			Generation string `json:"generation"`
			AfterSeq   *int64 `json:"afterSeq"`
		} `json:"sync"`
	}
	_ = json.Unmarshal(raw, &req)

	searchQuery := req.SearchQuery
	if strings.TrimSpace(searchQuery) == "" {
		searchQuery = req.Search
	}
	sortField := req.Sort
	if sortField == "" && len(req.SortKeys) > 0 {
		sortField = req.SortKeys[0].Key
	}

	limit := req.Limit
	cursor := req.Cursor
	if req.Page != nil {
		if req.Page.Limit > 0 {
			limit = req.Page.Limit
		}
		if req.Page.Cursor != "" {
			cursor = req.Page.Cursor
		}
	}
	scope := strings.ToLower(strings.TrimSpace(req.Scope))
	if scope == "" {
		// History pages over the whole directory: Node defaults it to includeArchived, so both
		// archived and live agents belong in the result. Defaulting to "archived" hid every
		// session that had not been archived yet.
		if reqType == "fetch_agent_history_request" {
			scope = "all"
		} else {
			scope = "active"
		}
	}

	// A sequenced agent read needs the whole active directory: a filter or an explicit page would
	// return a subset and then stamp a cursor claiming to cover the rest. Node enforces
	// `scope=active` with no filter for the same reason.
	agentCursor, sequenced := parseSyncCursor(raw, "sync")
	if sequenced && (len(req.Filter) > 0 || strings.TrimSpace(searchQuery) != "") {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId":   req.RequestID,
			"requestType": reqType,
			"error":       "Sequenced agent directory reads require no filter or search.",
			"code":        "invalid_request",
		})
		return
	}
	if sequenced {
		scope = "active"
		limit = 0
		cursor = ""
		if s.chief != nil && strings.TrimSpace(os.Getenv("BYSPACE_DISABLE_HOME_WORKSPACE")) != "1" {
			_, _ = s.chief.EnsureMainAgent()
		}
	}

	allRecords, _ := s.store.ListAgents()
	checker := s.scopeCheckerForSink(sink)
	activeOrHist := make([]store.AgentRecord, 0, len(allRecords))
	for _, rec := range allRecords {
		if isClientHiddenAgent(rec) {
			continue
		}
		if checker != nil && !checker.allowsAgentRecord(rec) {
			continue
		}
		switch scope {
		case "all":
			activeOrHist = append(activeOrHist, rec)
		case "archived":
			if rec.ArchivedAt != nil {
				activeOrHist = append(activeOrHist, rec)
			}
		default: // "active"
			if rec.ArchivedAt == nil {
				activeOrHist = append(activeOrHist, rec)
			}
		}
	}
	records, hasMore, nextCursor := s.filterAndSortAgents(activeOrHist, searchQuery, req.Filter, sortField, limit, cursor)

	projects, _ := s.store.ListProjects()
	workspaces, _ := s.store.ListWorkspaces()

	prjByID := make(map[string]store.ProjectRecord, len(projects))
	for _, p := range projects {
		prjByID[p.ProjectID] = p
	}
	wsByID := make(map[string]store.WorkspaceRecord, len(workspaces))
	for _, w := range workspaces {
		wsByID[w.WorkspaceID] = w
	}

	entries := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		agentPayload := s.buildAgentSnapshotPayload(rec)
		projKey := rec.Cwd
		projName := filepath.Base(rec.Cwd)
		wsName := projName
		var branch any
		ws, hasWorkspace := wsByID[rec.WorkspaceID]
		if hasWorkspace {
			if ws.Branch != nil {
				branch = *ws.Branch
			}
			prj, hasPrj := prjByID[ws.ProjectID]
			if hasPrj {
				projKey = prj.RootPath
				projName = prj.DisplayName
				if prj.CustomName != nil && strings.TrimSpace(*prj.CustomName) != "" {
					projName = strings.TrimSpace(*prj.CustomName)
				}
				wsName = deriveWorkspaceDescriptorName(ws, projName, prj.Kind, ws.Kind)
			} else {
				wsName = deriveWorkspaceDescriptorName(ws, projName, "git", ws.Kind)
			}
		}
		// Node resolves a placement per workspace and drops the row when it has none, which is how
		// a session whose project was removed stops showing up in history. Synthesizing a placement
		// from the cwd keeps it in every later query, and a search cannot filter out what a
		// different host already answered for.
		if reqType == "fetch_agent_history_request" && hasWorkspace {
			// Node deletes the project record on removal, so a missing or archived project is what
			// takes the row out of history.
			if prj, ok := prjByID[ws.ProjectID]; !ok || prj.ArchivedAt != nil {
				continue
			}
		}
		entry := map[string]any{
			"agent": agentPayload,
			"project": map[string]any{
				"projectKey":    projKey,
				"projectName":   projName,
				"workspaceName": wsName,
				"checkout": map[string]any{
					"cwd":                    rec.Cwd,
					"isGit":                  true,
					"currentBranch":          branch,
					"remoteUrl":              nil,
					"isBySpaceOwnedWorktree": false,
					"mainRepoRoot":           nil,
				},
			},
		}
		// searchScore / searchMatches let the client highlight the matched span; syncSeq is the
		// per-entry cursor the directory replica advances on change.
		if searchQuery != "" {
			if score, ok := scoreAgentHistoryCandidate(searchQuery, rec, s.buildProjectPlacementForRecord(rec)); ok {
				entry["searchScore"] = score
			}
			entry["searchMatches"] = describeAgentHistoryMatches(searchQuery, rec, s.buildProjectPlacementForRecord(rec))
		}
		entries = append(entries, entry)
	}

	respType := "fetch_agents_response"
	if reqType == "fetch_agent_history_request" {
		respType = "fetch_agent_history_response"
	}
	payload := map[string]any{
		"requestId": req.RequestID,
		"entries":   entries,
		"pageInfo": map[string]any{
			"nextCursor": nextCursor,
			"prevCursor": nil,
			"hasMore":    hasMore,
		},
	}
	payload["subscriptionId"] = nil
	if req.Subscribe != nil && req.Subscribe.SubscriptionID != "" {
		payload["subscriptionId"] = req.Subscribe.SubscriptionID
	}
	entries, meta := s.directory.SynchronizeAgents(entries, agentCursor, sequenced)
	if sequenced {
		s.markDirectorySyncSink(sink)
	}
	payload["entries"] = entries
	payload["sync"] = syncFromMetadata(meta)
	if reqType == "fetch_agent_history_request" {
		payload["searchTruncated"] = false
	}
	_ = s.sendSessionMsg(ctx, sink, respType, payload)
}

func (s *Server) handleCreateAgent(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		LaunchSelection *launchSelection `json:"launchSelection"`
		AgentProfile    string           `json:"agentProfile"`
		RequestID       string           `json:"requestId"`
		WorkspaceID     string           `json:"workspaceId"`
		InitialPrompt   *string          `json:"initialPrompt"`
		MessageID       string           `json:"messageId"`
		IdempotencyKey  string           `json:"idempotencyKey"`
		CallerAgentID   string           `json:"callerAgentId"`
		WorktreeName    string           `json:"worktreeName"`
		// Worktree is the structured intent: branch off a new branch, check out an existing one,
		// or check out a change request. `worktreeName` is the simple form; this is the one the UI
		// uses, and ignoring it meant every worktree agent landed on the default branch.
		Worktree     *agentWorktreeRequest `json:"worktree"`
		OutputSchema any                   `json:"outputSchema"`
		AutoArchive  any                   `json:"autoArchive"`
		// Env is the per-agent environment. It rides on top of the daemon's own, with the BySpace
		// identity variables applied last so an agent cannot rename itself.
		Env    map[string]string `json:"env"`
		Images []struct {
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
		} `json:"images"`
		Attachments []promptAttachment `json:"attachments"`
		// Labels sit at the top level of create_agent_request, not inside config: reading only
		// config.labels dropped every label the client sent, including the parent link that groups a
		// delegated agent under its caller.
		Labels     map[string]string `json:"labels"`
		Background *bool             `json:"background"`
		Config     createAgentConfig `json:"config"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return
	}

	cwd := strings.TrimSpace(req.Config.Cwd)

	// A child agent's directory is resolved against its parent's, not against the daemon's working
	// directory: an agent working in a worktree that spawns a helper with cwd "packages/app" means
	// that path inside the worktree. Falling back to os.Getwd() put the child in the daemon's own
	// directory, which is almost never where the parent is.
	var reviewKey *string
	caller := strings.TrimSpace(req.CallerAgentID)
	if parentID := cmp.Or(caller, strings.TrimSpace(req.Labels[ParentAgentIDLabel])); parentID != "" {
		if parent := s.findAgentRecord(parentID); parent != nil {
			if dir := strings.TrimSpace(parent.Cwd); caller != "" && dir != "" {
				cwd = resolveChildCwd(dir, cwd)
			}
			if agentlabels.IsChiefSession(parent.Labels) {
				reviewKey = s.chief.reviewDestination(*parent)
			}
		}
	}

	if err := s.prepareAgentLaunch(ctx, &req.Config, req.AgentProfile, req.LaunchSelection, cwd, req.WorkspaceID, req.CallerAgentID); err != nil {
		_ = s.sendSessionMsg(ctx, sink, "status", map[string]any{"status": "agent_create_failed", "requestId": req.RequestID, "error": err.Error()})
		return
	}
	if strings.TrimSpace(req.IdempotencyKey) != "" {
		if existing, ok := s.lookupIdempotentAgent(req.IdempotencyKey); ok {
			_ = s.sendSessionMsg(ctx, sink, "status", map[string]any{
				"status":    "agent_created",
				"agentId":   existing.ID,
				"requestId": req.RequestID,
				"agent":     s.buildAgentSnapshotPayload(existing),
			})
			return
		}
	}

	var launch *agentWorktreeLaunch
	fail := func(err error) {
		if launch != nil {
			if cleanupErr := s.rollbackAgentWorktree(context.WithoutCancel(ctx), launch); cleanupErr != nil {
				err = fmt.Errorf("%w (check worktree %s: %v)", err, launch.path, cleanupErr)
			}
		}
		_ = s.sendSessionMsg(ctx, sink, "status", map[string]any{
			"status": "agent_create_failed", "requestId": req.RequestID, "error": err.Error(),
		})
	}

	var ws *store.WorkspaceRecord
	if (req.Worktree != nil && strings.TrimSpace(req.Worktree.Mode) != "") || strings.TrimSpace(req.WorktreeName) != "" {
		var err error
		launch, err = s.createAgentWorktree(ctx, cwd, req.Worktree, req.WorktreeName)
		if err != nil {
			fail(err)
			return
		}
		cwd = launch.path
		ws = &launch.workspace
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if absCwd, err := filepath.Abs(cwd); err == nil {
		cwd = absCwd
	}

	if explicit := strings.TrimSpace(req.WorkspaceID); explicit != "" {
		ws = s.findWorkspaceRecord(explicit)
		if ws == nil || ws.ArchivedAt != nil {
			fail(fmt.Errorf("unknown workspace: %s", explicit))
			return
		}
		// `run --workspace` omits cwd so the selected checkout supplies it.
		if launch == nil && strings.TrimSpace(req.Config.Cwd) == "" {
			cwd = ws.Cwd
		}
	}
	if ws == nil {
		_, inferred, ensureErr := s.ensureWorkspaceForCwd(cwd)
		if ensureErr != nil {
			fail(ensureErr)
			return
		}
		inferredCopy := inferred
		ws = &inferredCopy
	}
	isHomeWs := false
	if ws != nil {
		for _, lbl := range ws.Labels {
			if lbl == store.HomeWorkspaceLabel {
				isHomeWs = true
				break
			}
		}
	}
	provider := strings.TrimSpace(req.Config.Provider)
	if isHomeWs && s.chief != nil {
		chiefCfg := s.chief.loadConfig()
		if provider == "" {
			provider = chiefCfg.Provider
		}
		if (req.Config.Model == nil || strings.TrimSpace(*req.Config.Model) == "") && strings.TrimSpace(chiefCfg.Model) != "" {
			m := strings.TrimSpace(chiefCfg.Model)
			req.Config.Model = &m
		}
		if (req.Config.ThinkingOptionID == nil || strings.TrimSpace(*req.Config.ThinkingOptionID) == "") && strings.TrimSpace(chiefCfg.Thinking) != "" {
			t := strings.TrimSpace(chiefCfg.Thinking)
			req.Config.ThinkingOptionID = &t
		}
		if (req.Config.ModeID == nil || strings.TrimSpace(*req.Config.ModeID) == "") && strings.TrimSpace(chiefCfg.Mode) != "" {
			mode := strings.TrimSpace(chiefCfg.Mode)
			req.Config.ModeID = &mode
		}
	}
	if provider == "" {
		provider = "pi"
	}
	if isHomeWs && provider != "pi" && provider != "opencode" {
		fail(fmt.Errorf("chief workspace only supports pi or opencode providers (got %q)", provider))
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	agentID := newAgentID()
	// The derived title is the first content line of the prompt, whitespace-collapsed and clamped
	// in characters. Slicing the raw prompt at 60 bytes produced a title containing a newline and
	// could cut a multi-byte character in half — the sidebar then showed a broken glyph and a
	// wrapped second line.
	derived := agenttitle.Resolve(derefOr(req.Config.Title, ""), derefOr(req.InitialPrompt, ""))
	var title *string
	if derived.Explicit != "" {
		explicit := derived.Explicit
		title = &explicit
	} else if derived.Provisional != "" {
		provisional := derived.Provisional
		title = &provisional
	}

	// Clients cannot forge daemon-owned session labels. Chief membership comes from the Home
	// workspace, not from a client-supplied agent label.
	agentLabels := agentlabels.StripReserved(req.Labels)
	for key := range agentLabels {
		// Two byspace.* families are the client's to set: the parent link (the client groups a child
		// under its parent by reading it, so dropping it made every delegated agent look unrelated)
		// and the open-tab markers. The rest stay daemon-owned, which is what keeps a forged
		// auto-archive label from outliving the request.
		if key == ParentAgentIDLabel || strings.HasPrefix(key, OpenAgentTabLabelPrefix) {
			continue
		}
		if strings.HasPrefix(key, "byspace.") {
			delete(agentLabels, key)
		}
	}
	if autoArchive, ok := req.AutoArchive.(bool); ok {
		agentLabels["byspace.auto-archive"] = map[bool]string{true: "true", false: "false"}[autoArchive]
	}
	if raw, ok := agentLabels[ParentAgentIDLabel]; ok && strings.TrimSpace(raw) == "" {
		// An empty parent is not a parent. The client reads a blank string as a real label and
		// would try to group under an id that cannot exist.
		delete(agentLabels, ParentAgentIDLabel)
	}
	var callerPtr *string
	if caller != "" {
		callerPtr = &caller
		// The parent relationship is carried in a label, not only in the field: the client groups a
		// child under its parent by reading `byspace.parent-agent-id`, so a child created without it
		// appears as an unrelated top-level agent. The constant existed and nothing wrote it.
		agentLabels[ParentAgentIDLabel] = caller
	}

	// A mode id is provider-specific, so a child created from a parent in another provider cannot
	// inherit it: the child would run with a mode its provider does not recognise, silently using
	// the provider default instead of the posture the caller asked for. Resolve refuses that unless
	// the intent can be bridged (both sides unattended) or the caller passed an explicit mode.
	resolveMode := s.resolveAgentMode
	if req.AgentProfile != "" {
		resolveMode = s.resolveProfileAgentMode
	}
	resolvedMode, modeErr := resolveMode(ctx, provider, cwd, req.Config.ModeID, callerPtr, false)
	if modeErr != nil {
		fail(modeErr)
		return
	}

	rec := store.AgentRecord{
		ID:             agentID,
		Provider:       provider,
		Cwd:            cwd,
		WorkspaceID:    ws.WorkspaceID,
		CreatedAt:      now,
		UpdatedAt:      now,
		Title:          title,
		ManualTitleSet: derived.Explicit != "",
		Labels:         agentLabels,
		LastStatus:     "idle",
		LastModeID:     resolvedMode,
		ParentAgentID:  callerPtr,
		ChiefReviewKey: reviewKey,
		Background:     req.Background != nil && *req.Background,
		Config: &store.AgentConfig{
			Model:            req.Config.Model,
			ThinkingOptionID: req.Config.ThinkingOptionID,
			ModeID:           resolvedMode,
			SystemPrompt:     req.Config.SystemPrompt,
			ProviderOptions:  req.Config.ProviderOptions,
			FeatureValues:    req.Config.FeatureValues,
			MCPServers:       stripInternalAgentMCPServer(req.Config.MCPServers),
			Env:              req.Env,
		},
	}

	mp, err := s.startOrGetPiAgent(rec)
	if err != nil {
		fail(err)
		return
	}

	if err := s.store.UpsertAgent(mp.recordSnapshot()); err != nil {
		// The provider process is already running; a create that cannot be recorded has to take it
		// back, or nothing will ever close it.
		s.discardCreatedAgent(mp, rec.ID)
		fail(err)
		return
	}

	if req.InitialPrompt != nil && (strings.TrimSpace(*req.InitialPrompt) != "" || len(req.Images) > 0 || len(req.Attachments) > 0) {
		// `byspace run --output-schema` constrains the reply. Codex and OpenCode honour it; a provider
		// that cannot fails the request instead of running the turn and printing prose as if the
		// schema had been applied — the caller asked for a JSON object and would parse the answer.
		if req.OutputSchema != nil {
			setter, ok := mp.session.(providers.OutputSchemaSetter)
			if !ok {
				s.discardCreatedAgent(mp, rec.ID)
				fail(fmt.Errorf("provider %q cannot honour an output schema", rec.Provider))
				return
			}
			if err := setter.SetNextOutputSchema(req.OutputSchema); err != nil {
				s.discardCreatedAgent(mp, rec.ID)
				fail(err)
				return
			}
		}
		initialOptimisticMessageID := normalizeOptimisticMessageID(req.MessageID)
		mp.session.SetNextOptimisticMessageID(initialOptimisticMessageID)
		createdImages := make([]pi.ImageContent, 0, len(req.Images))
		for _, img := range req.Images {
			if img.Data == "" {
				continue
			}
			createdImages = append(createdImages, pi.ImageContent{Type: "image", Data: img.Data, MimeType: img.MimeType})
		}
		createdText := appendAttachmentHints(*req.InitialPrompt, req.Attachments)
		if s.chief != nil {
			s.chief.OnWebPromptSubmitted(mp.recordSnapshot(), createdText)
		}
		// Admitted before the provider takes it, so a sweep that starts in between leaves the
		// freshly created runtime alone.
		promptErr := errIdleRestartCommitted
		if s.holdPromptAdmission(mp) {
			promptErr = s.promptSession(ctx, mp, createdText, createdImages)
			s.releasePromptAdmission(mp)
		}
		if promptErr != nil {
			s.discardCreatedAgent(mp, rec.ID)
			fail(promptErr)
			return
		}
		mp.bindPrompt("", initialOptimisticMessageID)
		s.appendSubmittedPromptRow(mp.recordSnapshot(), mp.session, initialOptimisticMessageID, createdText)
		createdRec := mp.recordSnapshot()
		createdStatus := resolveAgentStatus(createdRec.LastStatus, mp.session.Status())
		createdNow := time.Now().UTC().Format(time.RFC3339Nano)
		_, createdUpdated, createdErr := s.store.UpdateAgent(agentID, func(rec *store.AgentRecord) bool {
			if rec.Provider != createdRec.Provider || rec.ArchivedAt != nil {
				return false
			}
			rec.LastStatus = createdStatus
			rec.UpdatedAt = createdNow
			return true
		})
		if createdErr != nil {
			slog.Warn("could not save new agent turn status", "agentId", agentID, "error", createdErr)
		} else if createdUpdated {
			mp.mutateRecord(func(rec *store.AgentRecord) {
				rec.LastStatus = createdStatus
				rec.UpdatedAt = createdNow
			})
		}
		s.rememberIdempotentAgent(req.IdempotencyKey, agentID)
	}

	createdSnapshot := mp.recordSnapshot()
	_ = s.sendSessionMsg(ctx, sink, "status", map[string]any{
		"status":    "agent_created",
		"agentId":   agentID,
		"requestId": req.RequestID,
		"agent":     s.buildAgentSnapshotPayload(createdSnapshot),
	})
	s.broadcastAgentUpdate(createdSnapshot)
	if req.InitialPrompt != nil && strings.TrimSpace(*req.InitialPrompt) != "" {
		if !createdSnapshot.ManualTitleSet {
			s.scheduleAgentAutoName(createdSnapshot, *req.InitialPrompt)
		} else if ws := s.findWorkspaceRecord(createdSnapshot.WorkspaceID); ws != nil && ws.BranchAutoNameEligible {
			s.scheduleWorktreeBranchAutoName(*ws, *req.InitialPrompt)
		}
	}
}

// Reject overlapping requests instead of queuing an interrupt that could target the next turn.
// Prompt can block for the whole run. Once it exposes a turn, Stop can take ownership immediately.
type turnTransition struct{ prompting atomic.Bool }

func (s *Server) beginTurnTransition(ctx context.Context, mp *managedPi, steer bool) (*turnTransition, error) {
	previous := mp.transition.Load()
	if previous != nil {
		if !previous.prompting.Load() {
			return nil, errors.New("turn change in progress")
		}
		if id, _ := mp.session.ActiveTurn(); id == "" {
			return nil, errors.New("prompt start in progress")
		}
	}
	change := new(turnTransition)
	if !mp.transition.CompareAndSwap(previous, change) {
		return nil, errors.New("turn change in progress")
	}
	if !steer {
		if err := mp.interruptTurn(ctx); err != nil {
			mp.transition.CompareAndSwap(change, nil)
			return nil, err
		}
	}
	// The runtime may have been reloaded while the provider was acknowledging the interrupt.
	agentID := mp.recordSnapshot().ID
	s.mu.Lock()
	current := s.agents[agentID]
	s.mu.Unlock()
	if current != mp || mp.closing.Load() {
		mp.transition.CompareAndSwap(change, nil)
		return nil, errors.New("agent runtime changed during interruption")
	}
	return change, nil
}

// A provider may acknowledge Abort before the terminal event, or reject it after a natural
// finish. Only wait while the captured turn still owns the session.
func (mp *managedPi) interruptTurn(ctx context.Context) error {
	sess := mp.session
	turn, _ := sess.ActiveTurn()
	if turn == "" && sess.Status() != "running" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := sess.Abort(ctx)
	current, _ := sess.ActiveTurn()
	if err == nil && current == turn && (current != "" || sess.Status() == "running") {
		err = sess.WaitForFinish(ctx)
		current, _ = sess.ActiveTurn()
	}
	if current == "" && sess.Status() != "running" {
		return nil
	}
	if current != turn {
		return errors.New("active turn changed during interruption")
	}
	if err != nil {
		return err
	}
	return errors.New("turn is still active after interruption")
}

func (s *Server) handleSendAgentMessage(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID          string                   `json:"requestId"`
		AgentID            string                   `json:"agentId"`
		Text               string                   `json:"text"`
		Prompt             string                   `json:"prompt"`
		MessageID          string                   `json:"messageId"`
		ActiveTurnBehavior string                   `json:"activeTurnBehavior"`
		ProviderSwitch     *providerSwitchSelection `json:"providerSwitch"`
		Images             []struct {
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
		} `json:"images"`
		Attachments []promptAttachment `json:"attachments"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return
	}
	text := req.Text
	if text == "" {
		text = req.Prompt
	}
	// A whitespace-only id is absent, not an id: two messages carrying " " would collide and one
	// would be dropped as a duplicate of the other.
	optimisticMessageID := resolveOptimisticMessageID(req.MessageID, newMessageID())

	images := make([]pi.ImageContent, 0, len(req.Images))
	for _, img := range req.Images {
		if img.Data == "" {
			continue
		}
		images = append(images, pi.ImageContent{Type: "image", Data: img.Data, MimeType: img.MimeType})
	}
	text = appendAttachmentHints(text, req.Attachments)

	// Reserve before unarchiving or interrupting: a replay must not disturb a later turn.
	track := normalizeOptimisticMessageID(req.MessageID) != ""
	if track {
		rawContent, err := json.Marshal([]any{text, images, req.Attachments, req.ProviderSwitch})
		if err != nil {
			return
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(rawContent))
		accepted, err := s.store.ReserveDelivery(req.AgentID, optimisticMessageID, digest)
		if err != nil || accepted {
			var problem any
			if err != nil {
				problem = err.Error()
			}
			_ = s.sendSessionMsg(ctx, sink, "send_agent_message_response", map[string]any{
				"requestId": req.RequestID, "agentId": req.AgentID, "accepted": accepted, "error": problem,
			})
			return
		}
		defer func() {
			if track {
				if err := s.store.FinishDelivery(req.AgentID, optimisticMessageID, false); err != nil {
					slog.Warn("could not release pending message receipt", "error", err)
				}
			}
		}()
	}

	// Sending a message to an archived agent unarchives the native thread before loading it.
	// Codex rejects thread/resume while archived, so loading first cannot work.
	if record, readErr := s.store.GetAgent(req.AgentID); readErr == nil && record != nil && record.ArchivedAt != nil {
		if _, archiveErr := s.unarchiveAgent(ctx, req.AgentID); archiveErr != nil {
			_ = s.sendSessionMsg(ctx, sink, "send_agent_message_response", map[string]any{
				"requestId": req.RequestID,
				"agentId":   req.AgentID,
				"accepted":  false,
				"error":     archiveErr.Error(),
			})
			return
		}
	}

	s.reloadExternallyModifiedPiRuntime(ctx, req.AgentID)
	var mp *managedPi
	var err error
	if req.ProviderSwitch != nil {
		var release func()
		caller, _ := s.verifiedChiefActor(sink, "", false)
		mp, release, err = s.switchProviderForTurn(ctx, req.AgentID, *req.ProviderSwitch, req.ActiveTurnBehavior == "interrupt", caller)
		if release != nil {
			defer release()
		}
	} else {
		mp, err = s.admitPrompt(req.AgentID)
	}
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "send_agent_message_response", map[string]any{
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"accepted":  false,
			"error":     err.Error(),
		})
		return
	}
	// The prompt is admitted from here until the handler is done with it: a sweep that starts
	// between the load and the provider taking the work must not collect a runtime that is about
	// to run, and a prompt that arrived during a collection has already waited for the release.
	defer s.releasePromptAdmission(mp)

	wantSteer := strings.EqualFold(strings.TrimSpace(req.ActiveTurnBehavior), "steer")
	var change *turnTransition
	if err = s.yieldChiefReview(ctx, mp); err == nil {
		change, err = s.beginTurnTransition(ctx, mp, wantSteer)
	}
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "send_agent_message_response", map[string]any{
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"accepted":  false,
			"error":     err.Error(),
		})
		return
	}

	// Stamped before the prompt: the provider's turn_started event can fire while Prompt is still
	// blocked, and the agent_update it triggers must already carry the new message time. Persist
	// before advancing memory or dispatching: a failed key write must not start a turn.
	stampedAt := time.Now().UTC().Format(time.RFC3339Nano)
	ownerID := mp.recordSnapshot().ID
	provider := mp.recordSnapshot().Provider
	_, updatedStamp, stampErr := s.store.UpdateAgent(ownerID, func(rec *store.AgentRecord) bool {
		if rec.Provider != provider || rec.ArchivedAt != nil {
			return false
		}
		rec.UpdatedAt = stampedAt
		rec.LastUserMessageAt = &stampedAt
		return true
	})
	if stampErr != nil || !updatedStamp {
		mp.transition.CompareAndSwap(change, nil)
		if stampErr == nil {
			stampErr = errors.New("agent record changed before send")
		}
		slog.Warn("could not save agent message timestamp", "agentId", ownerID, "error", stampErr)
		_ = s.sendSessionMsg(ctx, sink, "send_agent_message_response", map[string]any{
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"accepted":  false,
			"error":     "save message timestamp: " + stampErr.Error(),
		})
		return
	}
	mp.mutateRecord(func(rec *store.AgentRecord) {
		rec.UpdatedAt = stampedAt
		rec.LastUserMessageAt = &stampedAt
	})

	// The row goes in after the prompt is accepted but before the turn can be observed: the provider
	// may echo it late or not at all, and the client that just sent it must be able to see it (and
	// rewind to it) either way. Writing it after Prompt also covers the commands the provider
	// answers itself — those come back with a row already, and storeSubmittedPromptRow leaves it
	// alone, which is what keeps a rewind trigger off a message the provider never took ownership of.
	if s.chief != nil {
		s.chief.OnWebPromptSubmitted(mp.recordSnapshot(), text)
	}
	mp.session.SetNextOptimisticMessageID(optimisticMessageID)
	// Node's steerOrReplaceActiveTurn returns {status:"inactive"} when the agent has no
	// active turn, and the caller then starts a normal turn. Steering unconditionally
	// would send `steer` to a provider whose turn already finished: pi accepts it as a
	// queued message that never becomes a turn, so the user's second message silently
	// disappears and the spinner never resolves.
	var promptErr error
	// joinRunningTurn records whether this send joined a turn that was already running. Only that
	// case needs the agent_update below: every other path starts a turn, and the provider event loop
	// broadcasts the running snapshot itself. Broadcasting twice would not just be redundant — the
	// duplicate arrives after the client has opened the turn optimistically and re-describes it with
	// a startedAt, which is the stamp the activity-continuity check reads as "the timer was running
	// before the turn was authoritative".
	turnID, _ := mp.session.ActiveTurn()
	joinRunningTurn := wantSteer && turnID != ""
	switch {
	case joinRunningTurn:
		promptErr = mp.session.Steer(ctx, text, images)
	case turnID != "" || mp.session.Status() == "running":
		// Other callers (including Chief) can start a turn outside the web request path.
		mp.session.SetNextOptimisticMessageID("")
		promptErr = errors.New("another turn is active")
	default:
		change.prompting.Store(true)
		previous, _ := mp.turns.lookup("")
		promptErr = s.promptSession(ctx, mp, text, images)
		if promptErr == nil {
			mp.bindPrompt(previous.id, optimisticMessageID)
		}
	}
	mp.transition.CompareAndSwap(change, nil)
	if promptErr != nil {
		_ = s.sendSessionMsg(ctx, sink, "send_agent_message_response", map[string]any{
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"accepted":  false,
			"error":     promptErr.Error(),
		})
		return
	}

	// The row goes in once the prompt is accepted but before the turn is observed: the provider may
	// echo it late (the mock's "Delay synthetic user message by" directive) or never, and the client
	// that just sent it has to be able to fetch the timeline and find it. A command the provider
	// answers itself already wrote its own row inside Prompt, and storeSubmittedPromptRow leaves that
	// one alone — which is what keeps a rewind trigger off a message the provider never owned.
	if track {
		track = false
		if err := s.store.FinishDelivery(req.AgentID, optimisticMessageID, true); err != nil {
			slog.Warn("could not confirm message receipt", "error", err)
		}
	}
	s.appendSubmittedPromptRow(mp.recordSnapshot(), mp.session, optimisticMessageID, text)
	s.persistProviderSwitchTimeline(mp)
	if actor, _ := s.verifiedChiefActor(sink, "", false); actor == "" {
		input := store.AgentInput{Timestamp: stampedAt, Kind: "message", MessageID: optimisticMessageID, MessageDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(text)))}
		if err := s.store.RecordAgentInput(req.AgentID, input); err != nil {
			slog.Warn("could not record direct message reference", "agentId", req.AgentID, "error", err)
		}
	}

	// A provider can accept the prompt and never start the turn. Without this wait the client shows
	// "working" with no way to tell it apart from a hung agent, and the message appears to vanish.
	// A steer has no new turn to wait for — the turn it joins is already running — so it is skipped.
	if !wantSteer {
		if startErr := s.waitForRunStart(ctx, req.AgentID, mp.recordSnapshot().Provider); startErr != nil {
			_ = s.sendSessionMsg(ctx, sink, "send_agent_message_response", map[string]any{
				"requestId": req.RequestID,
				"agentId":   req.AgentID,
				"accepted":  false,
				"error":     startErr.Error(),
			})
			return
		}
	}

	status := resolveAgentStatus(mp.recordSnapshot().LastStatus, mp.session.Status())
	_, updatedSent, sentErr := s.store.UpdateAgent(ownerID, func(rec *store.AgentRecord) bool {
		if rec.Provider != provider || rec.ArchivedAt != nil {
			return false
		}
		rec.LastStatus = status
		return true
	})
	sent := mp.recordSnapshot()
	sentOK := false
	if sentErr == nil && updatedSent {
		sent = mp.mutateRecord(func(rec *store.AgentRecord) {
			rec.LastStatus = status
		})
		sentOK = true
	} else {
		if sentErr == nil {
			sentErr = errors.New("agent record changed before status save")
		}
		slog.Warn("could not save agent send status", "agentId", ownerID, "error", sentErr)
	}

	// A steer into a running turn produces no provider turn event, so nothing else would tell the
	// clients that this agent has a new message time.
	if joinRunningTurn && sentOK {
		s.broadcastAgentUpdate(sent)
	}

	s.maybeScheduleAgentAutoNameOnFirstMessage(req.AgentID, text)

	_ = s.sendSessionMsg(ctx, sink, "send_agent_message_response", map[string]any{
		"requestId": req.RequestID,
		"agentId":   req.AgentID,
		"accepted":  true,
		"error":     nil,
	})
}

func (s *Server) handleFetchAgentTimeline(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID   string `json:"requestId"`
		AgentID     string `json:"agentId"`
		Direction   string `json:"direction"`
		Projection  string `json:"projection"`
		MergeWindow bool   `json:"mergeWindow"`
		// limit bounds a windowed fetch; 0 means "server default".
		Limit  int `json:"limit"`
		Cursor *struct {
			Epoch string `json:"epoch"`
			Seq   int    `json:"seq"`
		} `json:"cursor"`
	}
	_ = json.Unmarshal(raw, &req)

	direction := req.Direction
	if direction == "" {
		if req.Cursor != nil {
			direction = "after"
		} else {
			direction = "tail"
		}
	}
	projection := req.Projection
	if projection == "" {
		projection = "projected"
	}

	s.reloadExternallyModifiedPiRuntime(ctx, req.AgentID)
	read, err := s.historyForRead(req.AgentID)
	if err != nil {
		// Node's shape for an agent that cannot be loaded (session.ts): every required field present
		// and empty. Leaving out agent/window/cursors/hasOlder/hasNewer made the client reject the
		// response as invalid and retry it forever instead of showing the error.
		_ = s.sendSessionMsg(ctx, sink, "fetch_agent_timeline_response", map[string]any{
			"requestId":   req.RequestID,
			"agentId":     req.AgentID,
			"agent":       nil,
			"direction":   direction,
			"projection":  projection,
			"epoch":       "",
			"reset":       false,
			"staleCursor": false,
			"gap":         false,
			"window":      map[string]any{"minSeq": 0, "maxSeq": 0, "nextSeq": 0},
			"startCursor": nil,
			"endCursor":   nil,
			"hasOlder":    false,
			"hasNewer":    false,
			"mergeWindow": req.MergeWindow,
			"entries":     []any{},
			"error":       err.Error(),
		})
		return
	}

	allTL := read.rows
	staleCursor := req.Cursor != nil && req.Cursor.Epoch != s.epoch
	if staleCursor {
		// Sequence numbers from an earlier daemon cannot address this timeline.
		direction = "tail"
	}

	// The window describes the whole timeline, not the page: minSeq/maxSeq are its bounds and
	// nextSeq is where the next live event lands. Pagination reads the same bounds so hasOlder and
	// hasNewer agree with what the window claims.
	//
	// A tool on an earlier row may finish last. Use the greatest surviving end,
	// not the stream counter: rewind truncates the rows but not the counter.
	// An inflated maxSeq can make the client discard the rewind as a no-op.
	winMin, winMax := 0, 0
	if len(allTL) > 0 {
		winMin = timelineSeqStartOf(allTL[0])
		for _, row := range allTL {
			winMin = min(winMin, timelineSeqStartOf(row))
			winMax = max(winMax, timelineSeqEndOf(row))
		}
	}

	limit := req.Limit
	if limit < 0 {
		limit = 0
	}
	if staleCursor && limit == 0 {
		const defaultEpochResetPageSize = 200
		limit = defaultEpochResetPageSize
	}
	cursorSeq := 0
	if req.Cursor != nil && !staleCursor {
		cursorSeq = req.Cursor.Seq
	}
	page := selectTimelinePage(projectTimelineRows(allTL, projection), direction, cursorSeq, limit, winMin, winMax)

	entries := make([]map[string]any, 0, len(page.entries))
	for _, e := range page.entries {
		collapsed := e.Collapsed
		if collapsed == nil {
			collapsed = []string{}
		}
		ranges := make([]map[string]any, 0, len(e.SourceSeqRanges))
		for _, r := range e.SourceSeqRanges {
			ranges = append(ranges, map[string]any{"startSeq": r.StartSeq, "endSeq": r.EndSeq})
		}
		entry := map[string]any{
			"provider":        read.record.Provider,
			"item":            e.Item,
			"timestamp":       e.Timestamp,
			"seqStart":        e.SeqStart,
			"seqEnd":          e.SeqEnd,
			"sourceSeqRanges": ranges,
			"collapsed":       collapsed,
		}
		if e.TurnID != "" {
			entry["turnId"] = e.TurnID
		}
		entries = append(entries, entry)
	}

	// Page cursors describe contiguous coverage, not the bounds of individual
	// items: a projected lifecycle may extend past either cursor.
	var startCursor, endCursor any
	if len(page.entries) > 0 {
		startCursor = map[string]any{"epoch": s.epoch, "seq": page.startSeq}
		endCursor = map[string]any{"epoch": s.epoch, "seq": page.endSeq}
	}
	_ = s.sendSessionMsg(ctx, sink, "fetch_agent_timeline_response", map[string]any{
		"requestId":   req.RequestID,
		"agentId":     req.AgentID,
		"agent":       s.buildAgentSnapshotPayload(read.record),
		"direction":   direction,
		"projection":  projection,
		"epoch":       s.epoch,
		"reset":       staleCursor,
		"staleCursor": staleCursor,
		"gap":         false,
		"window": map[string]any{
			"minSeq":  winMin,
			"maxSeq":  winMax,
			"nextSeq": read.nextSeq,
		},
		"startCursor": startCursor,
		"endCursor":   endCursor,
		"hasOlder":    page.hasOlder,
		"hasNewer":    page.hasNewer,
		"mergeWindow": req.MergeWindow && !staleCursor,
		"entries":     entries,
		"error":       nil,
	})
}

// timelineSeqStartOf is the first source seq an entry occupies.
func timelineSeqStartOf(e pi.TimelineEntry) int {
	start := e.Seq
	if start <= 0 {
		start = 1
	}
	return start
}

// timelineSeqEndOf is the last source seq an entry occupies. A streamed message spans seq..seqEnd;
// a discrete item has seqEnd == seq (or an unset seqEnd, which means the same seq).
func timelineSeqEndOf(e pi.TimelineEntry) int {
	end := e.SeqEnd
	if start := timelineSeqStartOf(e); end < start {
		end = start
	}
	return end
}

// timelinePage is one fetch's selection plus the coverage flags the client pages on.
type timelinePage struct {
	entries  []projectedEntry
	startSeq int
	endSeq   int
	hasOlder bool
	hasNewer bool
}

// selectTimelinePage pages projected items in display order. Backward pages own
// items by start, so a tool can finish beyond the page that contains it. Forward
// catch-up also owes updates to items already started at the requested cursor.
func selectTimelinePage(all []projectedEntry, direction string, cursorSeq, limit, winMin, winMax int) timelinePage {
	if len(all) == 0 {
		return timelinePage{}
	}
	start, end := winMin, winMax
	forward := direction == "after"
	if forward {
		start = max(winMin, cursorSeq+1)
	} else if direction == "before" {
		end = min(winMax, cursorSeq-1)
	}
	rows := all
	if start > winMin || end < winMax {
		rows = make([]projectedEntry, 0, len(all))
		for _, e := range all {
			if e.SeqEnd >= start && e.SeqStart <= end {
				rows = append(rows, e)
			}
		}
	}
	if limit > 0 && limit < len(rows) {
		cut, boundary := timelinePageCut(rows, limit, forward)
		// Keep small overlap groups together even for single-row requests.
		budget := max(8, 2*limit)
		if forward && cut > budget {
			rows, end = splitTimelineUpdates(rows, start, limit, budget)
		} else if forward && cut < len(rows) {
			rows, end = rows[:cut], boundary-1
		} else if !forward && cut > 0 {
			rows, start = rows[cut:], boundary
		}
	}
	return timelinePage{entries: rows, startSeq: start, endSeq: end, hasOlder: start > winMin, hasNewer: end < winMax}
}

// When whole lifecycles exceed the page budget, count new rows at their
// starts and already displayed rows only at their last update. Sort the
// positions, then filter in display order so completions don't reorder tools.
func splitTimelineUpdates(rows []projectedEntry, start, limit, budget int) ([]projectedEntry, int) {
	position := func(e projectedEntry) int {
		if e.SeqStart < start {
			return e.SeqEnd
		}
		return e.SeqStart
	}
	// A new row also needs every earlier display start on this page. Old
	// rows already have display positions, so their ends can page independently.
	type event struct{ seq, requiredStart int }
	events := make([]event, len(rows))
	var latestStart int
	for i, e := range rows {
		events[i].seq = position(e)
		if e.SeqStart >= start {
			latestStart = max(latestStart, e.SeqStart)
			events[i].requiredStart = latestStart
		}
	}
	slices.SortFunc(events, func(a, b event) int { return cmp.Compare(a.seq, b.seq) })
	// Back off to an earlier cut if the next group exceeds the budget.
	// A scalar cursor cannot divide a first group of tied or inverted starts.
	var end, required int
	for i, e := range events {
		if i >= budget && end != 0 {
			break
		}
		required = max(required, e.requiredStart)
		if i+1 < len(events) && events[i+1].seq <= max(required, e.seq) {
			continue
		}
		end = e.seq
		if i+1 >= limit {
			break
		}
	}
	page := make([]projectedEntry, 0, limit)
	for _, e := range rows {
		if position(e) <= end {
			page = append(page, e)
		}
	}
	return page, end
}

// A scalar cursor can split the display order only where every left-hand
// start precedes every right-hand start. Forward paging must also cover all
// left-hand ends or the next request would replay the same long-running tool.
// Treat limit as a target and extend the page to the nearest safe cut.
func timelinePageCut(rows []projectedEntry, limit int, forward bool) (cut, boundary int) {
	suffixMin := make([]int, len(rows))
	suffixMin[len(rows)-1] = rows[len(rows)-1].SeqStart
	for i := len(rows) - 2; i >= 0; i-- {
		suffixMin[i] = min(rows[i].SeqStart, suffixMin[i+1])
	}
	if forward {
		cut = len(rows)
	}
	var prefixMax int
	for i := 1; i < len(rows); i++ {
		if forward {
			prefixMax = max(prefixMax, rows[i-1].SeqEnd)
		} else {
			prefixMax = max(prefixMax, rows[i-1].SeqStart)
		}
		if prefixMax >= suffixMin[i] {
			continue
		}
		if forward && i >= limit {
			return i, suffixMin[i]
		}
		if !forward && len(rows)-i >= limit {
			cut, boundary = i, suffixMin[i]
		}
	}
	return cut, boundary
}

func waitForFinishFailureStatus(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "error"
}

func (s *Server) handleWaitForFinish(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string        `json:"requestId"`
		AgentID   string        `json:"agentId"`
		TimeoutMs int           `json:"timeoutMs"`
		Turn      *turnSelector `json:"turn"`
	}
	_ = json.Unmarshal(raw, &req)
	if req.Turn != nil {
		s.handleScopedWait(ctx, sink, req.RequestID, req.AgentID, *req.Turn, req.TimeoutMs)
		return
	}

	if rec, recErr := s.store.GetAgent(req.AgentID); recErr == nil && rec != nil && rec.LastStatus == "error" && rec.LastError != nil && strings.TrimSpace(*rec.LastError) != "" {
		s.mu.Lock()
		loaded := s.agents[req.AgentID] != nil
		s.mu.Unlock()
		if !loaded {
			_ = s.sendSessionMsg(ctx, sink, "wait_for_finish_response", map[string]any{
				"requestId":   req.RequestID,
				"status":      "error",
				"final":       s.buildAgentSnapshotPayload(*rec),
				"error":       *rec.LastError,
				"lastMessage": nil,
			})
			return
		}
	}

	mp, err := s.ensureAgentLoaded(req.AgentID)
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "wait_for_finish_response", map[string]any{
			"requestId": req.RequestID,
			"status":    "error",
			"final":     nil,
			"error":     err.Error(),
			// lastMessage is the assistant's final text; CLI `byspace wait` prints it.
			"lastMessage": nil,
		})
		return
	}

	wctx := ctx
	var cancel context.CancelFunc
	if req.TimeoutMs > 0 {
		wctx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutMs)*time.Millisecond)
		defer cancel()
	}

	if err := mp.session.WaitForFinish(wctx); err != nil {
		status := waitForFinishFailureStatus(err)
		_ = s.sendSessionMsg(ctx, sink, "wait_for_finish_response", map[string]any{
			"requestId":   req.RequestID,
			"status":      status,
			"final":       nil,
			"error":       err.Error(),
			"lastMessage": mp.session.LastAssistantText(),
		})
		return
	}

	// The event goroutine writes the same record when the turn completes, which is what this
	// request was waiting for. Persist the final status before advancing the live record.
	waitRecord := mp.recordSnapshot()
	waitProvider := waitRecord.Provider
	waitStatus := resolveAgentStatus(waitRecord.LastStatus, mp.session.Status())
	waitNow := time.Now().UTC().Format(time.RFC3339Nano)
	_, updatedWait, waitPersistErr := s.store.UpdateAgent(waitRecord.ID, func(rec *store.AgentRecord) bool {
		if rec.Provider != waitProvider || rec.ArchivedAt != nil {
			return false
		}
		rec.LastStatus = waitStatus
		rec.UpdatedAt = waitNow
		return true
	})
	if waitPersistErr != nil || !updatedWait {
		if waitPersistErr == nil {
			waitPersistErr = errors.New("agent record changed before saving final status")
		}
		slog.Warn("could not save wait_for_finish status", "agentId", waitRecord.ID, "error", waitPersistErr)
		_ = s.sendSessionMsg(ctx, sink, "wait_for_finish_response", map[string]any{
			"requestId":   req.RequestID,
			"status":      "error",
			"final":       nil,
			"error":       waitPersistErr.Error(),
			"lastMessage": mp.session.LastAssistantText(),
		})
		return
	}
	var finalRecord store.AgentRecord
	s.mu.Lock()
	if s.agents[waitRecord.ID] == mp {
		finalRecord = mp.mutateRecord(func(rec *store.AgentRecord) {
			rec.LastStatus = waitStatus
			rec.UpdatedAt = waitNow
		})
	} else {
		finalRecord = mp.recordSnapshot()
	}
	s.mu.Unlock()

	// The schema's enum is idle | error | permission | timeout. A finished turn is "idle", not
	// "completed" — an invented value made the client reject the response and reject its promise, so
	// `byspace run` failed even though the turn had succeeded. A turn that failed is "error": node
	// derives the status from the daemon's own lifecycle, and reporting idle for a failure left the
	// caller with no way to tell the run apart from a clean one.
	//
	// "permission" is the third state a caller can be parked in: a provider that raised a permission
	// request keeps the turn open until it is answered, so the session is not busy but the run is not
	// finished either. node reports it from `waitForAgentEvent`'s permission shortcut, and callers
	// (the CLI's `byspace wait`, the sidebar and the e2e permission specs) read it to know the turn
	// is waiting on a human rather than done. Deriving it from the still-pending list is the same
	// fact by a different route.
	finalStatus := "idle"
	switch {
	case finalRecord.LastStatus == "error":
		finalStatus = "error"
	case len(mp.session.PendingPermissions()) > 0:
		finalStatus = "permission"
	}
	// The error text mirrors node's resolveWaitForFinishError: the recorded failure, or a fallback.
	var waitErr any
	if finalStatus == "error" {
		message := "Agent failed"
		if finalRecord.LastError != nil && strings.TrimSpace(*finalRecord.LastError) != "" {
			message = *finalRecord.LastError
		}
		waitErr = message
	}
	finalText := mp.session.LastAssistantText()
	_ = s.sendSessionMsg(ctx, sink, "wait_for_finish_response", map[string]any{
		"requestId": req.RequestID,
		"status":    finalStatus,
		// `final` is the full agent snapshot, not an ad-hoc summary: clients merge it into
		// their agent map, and `lastMessage` is what `byspace wait` prints.
		"final":       s.buildAgentSnapshotPayload(finalRecord),
		"error":       waitErr,
		"lastMessage": finalText,
	})
}

func (s *Server) ensureAgentLoaded(agentID string) (*managedPi, error) {
	s.mu.Lock()
	// A collection that is closing this agent's runtime holds a gate. Loading now would resurrect a
	// runtime that is on its way out, so wait for the release first.
	s.waitForIdleCollectionLocked(agentID)
	s.waitForLifecycleGateLocked(agentID)
	if s.closing {
		s.mu.Unlock()
		return nil, errors.New("server is closing")
	}
	if mp, ok := s.agents[agentID]; ok {
		s.mu.Unlock()
		return mp, nil
	}
	// Concurrent requests for the same agent must share one initialization. Without this,
	// two requests arriving while an agent is cold both see "not loaded" and each spawns a
	// provider process — the loser's process is orphaned and keeps the session file open.
	if pending, ok := s.agentLoads[agentID]; ok {
		s.mu.Unlock()
		<-pending.done
		s.mu.Lock()
		if s.closing {
			s.mu.Unlock()
			return nil, errors.New("server is closing")
		}
		mp, exists := s.agents[agentID]
		loadErr := pending.err
		if s.agentLoads[agentID] == pending {
			delete(s.agentLoads, agentID)
		}
		s.mu.Unlock()
		if exists {
			return mp, nil
		}
		if loadErr != nil {
			return nil, loadErr
		}
		return nil, fmt.Errorf("agent %s failed to load", agentID)
	}
	load := &agentLoad{done: make(chan struct{})}
	if s.agentLoads == nil {
		s.agentLoads = make(map[string]*agentLoad)
	}
	s.agentLoads[agentID] = load
	s.mu.Unlock()

	mp, err := s.loadAgent(agentID)

	s.mu.Lock()
	load.err = err
	close(load.done)
	// A finished load must not stay in the map. The idle sweep reads this map to learn whether a
	// load is in flight, and a stale entry would veto collection forever; worse, the next prompt
	// after a collection would wait on it and be told the agent "failed to load" instead of
	// resuming the durable session.
	if s.agentLoads[agentID] == load {
		delete(s.agentLoads, agentID)
	}
	s.mu.Unlock()
	return mp, err
}

// loadAgent performs the actual read-and-spawn, with no locking expectations.
func (s *Server) loadAgent(agentID string) (*managedPi, error) {
	rec, err := s.store.GetAgent(agentID)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, fmt.Errorf("agent not found: %s", agentID)
	}
	// An archived agent is history, not a runnable session. Resuming it would resurrect a
	// conversation the user removed from the sidebar and start spending tokens on it again.
	if rec.ArchivedAt != nil {
		return nil, fmt.Errorf("agent is archived: %s", agentID)
	}
	// A record pointing at a provider this build does not register cannot be resumed; say so
	// instead of spawning a command that does not exist. A provider the user added exists only in
	// config, so the config counts as a registration — otherwise an agent created from a profile
	// could be created but never resumed.
	if !providers.IsKnownProvider(rec.Provider) && !providers.IsConfiguredProvider(s.store.LoadDaemonConfig(), rec.Provider) {
		return nil, fmt.Errorf("agent %s references unavailable provider %q", agentID, rec.Provider)
	}
	return s.startOrGetPiAgent(*rec)
}

// chiefProtectedPaths are the files a Chief session may read but never write: the journal, its
// cursors and the archive position. The generated pi extension blocks a tool call that writes
// one of them, so only the runtime ever does.
func (s *Server) chiefProtectedPaths(rec store.AgentRecord) []string {
	if s.chief == nil || !s.chief.isHomeAgent(rec) {
		return nil
	}
	ws := s.chief.workspaceDir()
	return []string{
		chief.JournalPath(ws),
		chief.CursorPath(ws),
		chief.DreamCursorPath(ws),
		chief.ArchivePositionPath(ws),
		chief.CheckpointDeliveryPath(ws),
	}
}

// chiefDreamToolPolicy is the write policy of a Dream run: read, write and edit, and only the
// memory it is allowed to consolidate. The generated pi extension narrows the active tool set
// and blocks every other call, so it is never a prompt instruction. Only pi can carry the guard,
// so a Dream run on any other protocol gets no policy: it keeps its tools and is verified after
// the fact instead (see chief.DreamScheduler.Run).
func (s *Server) chiefDreamToolPolicy(rec store.AgentRecord) *pi.ToolPolicy {
	if rec.Labels[agentlabels.ChiefDreamSessionLabel] != "true" {
		return nil
	}
	spec := providers.ResolveProviderSpecWithConfig(rec.Provider, s.providerConfigFor(rec.Provider))
	if spec.Protocol != "pi-rpc" {
		return nil
	}
	return &pi.ToolPolicy{
		Tools:         []string{"read", "write", "edit"},
		WritableFiles: chief.DreamWritableFiles(),
		WritableDirs:  chief.DreamWritableDirs(),
		Root:          rec.Cwd,
	}
}

func (s *Server) startOrGetPiAgent(rec store.AgentRecord) (*managedPi, error) {
	if _, err := s.sessionProvider(providerOrDefault(rec.Provider)); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return nil, errors.New("server is closing")
	}
	if existing, ok := s.agents[rec.ID]; ok {
		s.mu.Unlock()
		return existing, nil
	}
	s.mu.Unlock()

	sess, rec, err := s.prepareAgentSession(rec)
	if err != nil {
		s.revokeAgentMCPTokenQuietly(rec.ID)
		return nil, err
	}
	return s.registerAgentSession(rec, sess)
}

func (s *Server) registerAgentSession(rec store.AgentRecord, sess providers.ManagedSession) (*managedPi, error) {
	sessionPath := nativeSessionHandle(rec)
	mp := &managedPi{
		record:    rec,
		session:   sess,
		runtimeID: newChiefUUID(),
		turns:     recentTurns{historyRows: len(sess.Timeline())},
	}

	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		s.revokeAgentMCPTokenQuietly(rec.ID)
		var closeErr error
		if session, ok := sess.(interface{ CloseAndWait() error }); ok {
			closeErr = session.CloseAndWait()
		} else {
			closeErr = sess.Close()
		}
		return nil, errors.Join(errors.New("server is closing"), closeErr)
	}
	persistInitially := rec.Persistence == nil && s.registerAgentPersistence()
	s.agents[rec.ID] = mp
	s.mu.Unlock()
	if sessionPath != "" && s.recordIsPiBacked(rec) {
		mp.setPiSessionBaseline(sessionPath)
	}

	if persistInitially {
		s.launchInitialAgentPersistenceSync(mp)
	}

	sess.OnEvent(func(ev map[string]any) {
		evType, _ := ev["type"].(string)
		nowStr := time.Now().UTC().Format(time.RFC3339Nano)
		s.mu.Lock()
		if s.agents[rec.ID] != mp || (mp.closing.Load() && evType != "process_exit") {
			s.mu.Unlock()
			return
		}
		// Reuse the settlement reservation: replacement cannot retire this
		// runtime after the ownership check while its callback is still writing.
		mp.settlingTurns++
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			mp.settlingTurns--
			s.mu.Unlock()
		}()

		// Custom Pi providers also emit raw agent_end before the settled BySpace event.
		_, isPi := sess.(*pi.Session)

		// Provider-local prompt admission events update the UI, but do not prove that a model
		// request started. Checkpoint delivery waits for each provider's execution signal instead.
		s.observeChiefProviderTurnStart(mp, sess, evType, ev)
		s.observeHandoffAdmission(mp, sess, evType, ev)

		switch evType {
		case "byspace_turn_started":
			turnID, _ := ev["turnId"].(string)
			mp.turns.record(turnID, turnRunning, "")
			// Poll while the turn runs so the context ring fills as tokens accumulate,
			// the same cadence as PiUsagePoller (every 3s).
			mp.startUsagePolling(s, sess)
			s.mu.Lock()
			mp.turnSeq++
			recStartCopy := mp.mutateRecord(func(rec *store.AgentRecord) {
				rec.LastStatus = "running"
				rec.UpdatedAt = nowStr
				// LastActivityAt is "when did this agent last do work", which is not the same as
				// when the record changed (a rename touches UpdatedAt). The client sorts and
				// groups by activity, so it has to be maintained separately.
				rec.LastActivityAt = nowStr
			})
			s.mu.Unlock()
			s.broadcastSessionMsg("agent_stream", map[string]any{
				"agentId":   rec.ID,
				"provider":  rec.Provider,
				"timestamp": nowStr,
				"event": map[string]any{
					"type":     "turn_started",
					"provider": rec.Provider,
					"turnId":   turnID,
				},
			})
			s.chief.receiveInbox(recStartCopy, inboxEvent{Kind: "started", TurnID: s.inboxTurnID(mp, turnID), At: nowStr})
			s.broadcastAgentUpdate(recStartCopy)

		case "turn_start":
			if !isPi {
				turnID, _ := ev["turnId"].(string)
				if turnID == "" {
					turnID, _ = sess.ActiveTurn()
				}
				mp.turns.record(turnID, turnRunning, "")
				s.mu.Lock()
				mp.turnSeq++
				recStartCopy := mp.mutateRecord(func(rec *store.AgentRecord) {
					rec.LastStatus = "running"
					rec.UpdatedAt = nowStr
					rec.LastActivityAt = nowStr
				})
				s.mu.Unlock()
				s.broadcastSessionMsg("agent_stream", map[string]any{
					"agentId":   rec.ID,
					"provider":  rec.Provider,
					"timestamp": nowStr,
					"event": map[string]any{
						"type":     "turn_started",
						"provider": rec.Provider,
					},
				})
				s.chief.receiveInbox(recStartCopy, inboxEvent{Kind: "started", TurnID: s.inboxTurnID(mp, turnID), At: nowStr})
				s.broadcastAgentUpdate(recStartCopy)
			}

		case "byspace_stream_timeline":
			seq, _ := ev["seq"].(int)
			turnID, _ := ev["turnId"].(string)
			if item, ok := ev["item"].(sdk.TimelineItem); ok && item.Type == "user_message" {
				item, visible := visibleUserTimelineItem(item)
				if !visible {
					break
				}
				ev["item"] = item
			}
			// The provider's echo of a submitted prompt is the row the daemon already wrote, so it is
			// not a new transcript entry: node reconciles the echo onto the submitted row at ingestion
			// and dispatches the row once. Broadcasting it again would render the same message twice
			// (the stream conformance test counts these) and move the client's copy from the row it
			// submitted onto a second one. Timeline fetches pick the echo up through dedupe, so the
			// client still ends up with the provider's message id.
			if item, ok := ev["item"].(sdk.TimelineItem); ok && item.Type == "user_message" && item.OptimisticMessageID != "" {
				if own := s.submittedPromptSeq(rec.ID, item.OptimisticMessageID); own != 0 && own != seq {
					break
				}
			}
			// Streamed deltas arrive here already merged, one frame per window, by the session that
			// numbered them (sdk.StreamFrames): merging here, after the seq was taken, broke the seq
			// continuity every client checks.
			event := map[string]any{
				"type":     "timeline",
				"provider": rec.Provider,
				"turnId":   turnID,
				"item":     ev["item"],
			}
			// Optional wire fields must be absent, not null: the client schema rejects null.
			if replace, ok := ev["replace"].(bool); ok {
				event["replace"] = replace
			}
			s.broadcastSessionMsg("agent_stream", map[string]any{
				"agentId":   rec.ID,
				"provider":  rec.Provider,
				"timestamp": nowStr,
				"seq":       seq,
				"epoch":     s.epoch,
				"event":     event,
			})
			if s.chief != nil {
				if item, ok := ev["item"].(sdk.TimelineItem); ok {
					if item.Type == "user_message" {
						s.chief.receiveMessage(mp.recordSnapshot(), firstNonEmptyTrimmed(item.OptimisticMessageID, item.MessageID), nowStr)
					}
					s.chief.OnAgentStreamItem(rec, item)
				}
			}

		case "message_end":
			if !isPi {
				hasAssistantRow := false
				for _, entry := range sess.Timeline() {
					if entry.Item.Type == "assistant_message" {
						hasAssistantRow = true
						break
					}
				}
				// Providers that already published their assistant row must not also send the
				// final-text fallback: the client treats that unsequenced row as a delta.
				if txt := sess.LastAssistantText(); !hasAssistantRow && txt != "" {
					s.broadcastSessionMsg("agent_stream", map[string]any{
						"agentId":   rec.ID,
						"provider":  rec.Provider,
						"timestamp": nowStr,
						"event": map[string]any{
							"type":     "timeline",
							"provider": rec.Provider,
							"item": map[string]any{
								"type": "assistant_message",
								"text": txt,
							},
						},
					})
				}
			}

		case "tool_execution_start", "tool_execution_end":
			if !isPi {
				tl := sess.Timeline()
				for i := len(tl) - 1; i >= 0; i-- {
					if tl[i].Item.Type == "tool_call" {
						s.broadcastSessionMsg("agent_stream", map[string]any{
							"agentId":   rec.ID,
							"provider":  rec.Provider,
							"timestamp": nowStr,
							"seq":       tl[i].Seq,
							"epoch":     s.currentTimelineEpoch(),
							"event": map[string]any{
								"type":     "timeline",
								"provider": rec.Provider,
								"item":     tl[i].Item,
							},
						})
						break
					}
				}
				s.publishSubagents(mp, rec.ID, sess.ListSubagents(rec.ID))
			}

		case "byspace_provider_subagents", "subagent_upsert":
			if sub, ok := ev["subagent"].(sdk.SubagentDescriptor); ok {
				s.publishSubagent(mp, rec.ID, sub)
			}

		case "extension_ui_request":
			mp.turns.notify()
			if perm := pi.MapExtensionUIRequestToPermission(ev); perm != nil {
				s.chief.receivePermission(mp, perm, nowStr)
				// Two consumers: the timeline renders an inline card from the agent_stream
				// event, and the permission modal listens for the dedicated
				// agent_permission_request message. Sending only the former left the modal
				// empty — `ask_user` prompts never appeared.
				s.broadcastSessionMsg("agent_stream", map[string]any{
					"agentId":   rec.ID,
					"provider":  rec.Provider,
					"timestamp": nowStr,
					"event": map[string]any{
						"type":     "permission_requested",
						"provider": rec.Provider,
						"request":  perm,
					},
				})
				s.broadcastSessionMsg("agent_permission_request", map[string]any{
					"agentId": rec.ID,
					"request": perm,
				})
				s.markAgentAttention(rec.ID, AttentionReasonPermission, nowStr)
			}

		case "session_info_updated":
			state, err := acpSelectionState(context.Background(), sess)
			if err != nil || state == nil {
				break
			}
			provider := mp.recordSnapshot().Provider
			_, persisted, persistErr := s.store.UpdateAgent(rec.ID, func(record *store.AgentRecord) bool {
				if record.Provider != provider || record.ArchivedAt != nil {
					return false
				}
				applyACPSessionInfo(record, state)
				return true
			})
			if persistErr != nil {
				slog.Warn("could not save session info", "agentId", rec.ID, "error", persistErr)
				break
			}
			if !persisted {
				break
			}
			s.mu.Lock()
			if s.agents[rec.ID] != mp {
				s.mu.Unlock()
				break
			}
			updated := mp.mutateRecord(func(record *store.AgentRecord) {
				applyACPSessionInfo(record, state)
			})
			s.mu.Unlock()
			s.broadcastAgentUpdate(updated)

		case "feature_values_changed":
			values, _ := ev["values"].(map[string]any)
			if len(values) == 0 {
				values, _ = ev["featureValues"].(map[string]any)
			}
			if len(values) == 0 {
				break
			}
			s.mu.Lock()
			if s.agents[rec.ID] != mp || mp.closing.Load() || mp.recordSnapshot().ArchivedAt != nil {
				s.mu.Unlock()
				return
			}
			expectedProvider := mp.recordSnapshot().Provider
			s.mu.Unlock()
			setFeatures := func(record *store.AgentRecord) {
				if record.Config == nil {
					record.Config = &store.AgentConfig{}
				}
				if record.Config.FeatureValues == nil {
					record.Config.FeatureValues = map[string]any{}
				}
				for key, value := range values {
					record.Config.FeatureValues[key] = value
				}
				record.UpdatedAt = nowStr
			}
			_, changed, err := s.store.UpdateAgent(rec.ID, func(record *store.AgentRecord) bool {
				if record.ArchivedAt != nil || record.Provider != expectedProvider {
					return false
				}
				setFeatures(record)
				return true
			})
			if err != nil {
				slog.Error("persist observed agent features", "agentId", rec.ID, "error", err)
				return
			}
			if !changed {
				return
			}
			s.mu.Lock()
			if s.agents[rec.ID] != mp || mp.closing.Load() || mp.recordSnapshot().ArchivedAt != nil {
				s.mu.Unlock()
				return
			}
			updated := mp.mutateRecord(setFeatures)
			s.mu.Unlock()
			s.broadcastAgentUpdate(updated)

		case "usage_updated", "mode_changed", "model_changed", "thinking_option_changed":
			event := map[string]any{"type": ev["type"], "provider": rec.Provider}
			switch ev["type"] {
			case "usage_updated":
				event["usage"] = ev["usage"]
				event["turnId"] = ev["turnId"]
			case "mode_changed":
				event["currentModeId"] = ev["currentModeId"]
				// Claude can leave plan mode inside the native session, without an RPC.
				// Keep the next launch and the displayed controls on that observed mode.
				mode, _ := ev["currentModeId"].(string)
				spec := providers.ResolveProviderSpecWithConfig(rec.Provider, s.providerConfigFor(rec.Provider))
				if spec.Protocol == "claude-stream" && mode != "" {
					// A callback can outlive its runtime. Serialize the ownership check and
					// persistence with replacement, and never recreate a removed/archived agent.
					s.mu.Lock()
					if s.agents[rec.ID] != mp || mp.closing.Load() || mp.recordSnapshot().ArchivedAt != nil {
						s.mu.Unlock()
						return
					}
					expectedProvider := mp.recordSnapshot().Provider
					s.mu.Unlock()
					setMode := func(record *store.AgentRecord) {
						if record.Config == nil {
							record.Config = &store.AgentConfig{}
						}
						record.Config.ModeID = &mode
						record.LastModeID = &mode
						record.UpdatedAt = nowStr
					}
					_, changed, err := s.store.UpdateAgent(rec.ID, func(record *store.AgentRecord) bool {
						if record.ArchivedAt != nil || record.Provider != expectedProvider {
							return false
						}
						setMode(record)
						return true
					})
					if err != nil {
						slog.Error("persist observed Claude mode", "agentId", rec.ID, "error", err)
						return
					}
					if !changed {
						return
					}
					s.mu.Lock()
					if s.agents[rec.ID] != mp || mp.closing.Load() || mp.recordSnapshot().ArchivedAt != nil {
						s.mu.Unlock()
						return
					}
					updated := mp.mutateRecord(setMode)
					s.mu.Unlock()
					s.broadcastAgentUpdate(updated)
				}
				event["availableModes"] = ev["availableModes"]
				if event["availableModes"] == nil {
					event["availableModes"] = []any{}
				}
			case "model_changed":
				event["runtimeInfo"] = map[string]any{"provider": rec.Provider, "sessionId": nil, "model": ev["modelId"]}
			case "thinking_option_changed":
				event["thinkingOptionId"] = ev["thinkingOptionId"]
			}
			s.broadcastSessionMsg("agent_stream", map[string]any{"agentId": rec.ID, "provider": rec.Provider, "timestamp": nowStr, "event": event})

		case "byspace_turn_canceled":
			defer s.beginChiefSettlement(mp, rec)()
			s.mu.Lock()
			baselineCancel := mp.recordSnapshot()
			s.mu.Unlock()
			provider := baselineCancel.Provider
			_, canceledUpdated, cancelPersistErr := s.store.UpdateAgent(rec.ID, func(current *store.AgentRecord) bool {
				if current.Provider != provider || current.ArchivedAt != nil {
					return false
				}
				current.LastStatus = "idle"
				current.UpdatedAt = nowStr
				return true
			})
			if cancelPersistErr != nil {
				slog.Warn("could not save canceled agent turn", "agentId", rec.ID, "error", cancelPersistErr)
				break
			}
			if !canceledUpdated {
				s.mu.Lock()
				stillLive := s.agents[rec.ID] == mp
				s.mu.Unlock()
				if !stillLive {
					break
				}
				candidate := baselineCancel.Clone()
				candidate.LastStatus = "idle"
				candidate.UpdatedAt = nowStr
				if err := s.store.UpsertAgent(candidate); err != nil {
					slog.Warn("could not save canceled agent turn", "agentId", rec.ID, "error", err)
					break
				}
			}
			turnID, _ := ev["turnId"].(string)
			mp.turns.record(turnID, turnCanceled, "")
			s.chief.receiveInbox(mp.recordSnapshot(), inboxEvent{Kind: "canceled", TurnID: s.inboxTurnID(mp, turnID), At: nowStr})
			// The client ends its "running" affordance on this, so a cancelled turn that never reports it leaves the
			// row spinning. The daemon also broadcasts turn_canceled on archive and close; this is the provider's own
			// interruption.
			mp.stopUsagePolling()
			s.mu.Lock()
			recCanceledCopy := mp.mutateRecord(func(rec *store.AgentRecord) {
				rec.LastStatus = "idle"
				rec.UpdatedAt = nowStr
			})
			s.mu.Unlock()
			s.broadcastSessionMsg("agent_stream", map[string]any{
				"agentId":   rec.ID,
				"provider":  rec.Provider,
				"timestamp": nowStr,
				"epoch":     s.epoch,
				"event": map[string]any{
					"type":           "turn_canceled",
					"timelineEndSeq": sess.StreamSeq(),
					"provider":       rec.Provider,
					"turnId":         ev["turnId"],
					"reason":         ev["reason"],
				},
			})
			s.broadcastAgentUpdate(recCanceledCopy)
			if s.chief != nil {
				s.chief.OnAgentTurnCanceled(recCanceledCopy)
			}

		case "byspace_turn_failed":
			// Same stale-event rule as a completion: a failure that arrives after the next turn has
			// started must not paint that turn red or inject a `[System Error]` row into it.
			if token, _ := ev["turnToken"].(string); token != "" && token != sess.TurnToken() {
				break
			}
			// A provider-reported failure ends the turn the same way a completion does, minus the success:
			// the client needs the status to leave running or the row spins forever. But it leaves running
			// into "error", not "idle" — a failed turn is not a finished one, and the sidebar, the hover
			// card and wait_for_finish all read that difference.
			defer s.beginChiefSettlement(mp, rec)()
			mp.stopUsagePolling()
			provider := mp.recordSnapshot().Provider
			var errorMessage string
			if message, ok := ev["error"].(string); ok {
				errorMessage = message
			}
			_, persisted, persistErr := s.store.UpdateAgent(rec.ID, func(rec *store.AgentRecord) bool {
				if rec.Provider != provider || rec.ArchivedAt != nil {
					return false
				}
				rec.LastStatus = "error"
				if errorMessage != "" {
					rec.LastError = &errorMessage
				}
				rec.UpdatedAt = nowStr
				return true
			})
			if persistErr != nil {
				slog.Warn("could not save failed agent turn", "agentId", rec.ID, "error", persistErr)
				break
			}
			if !persisted {
				break
			}
			s.mu.Lock()
			if s.agents[rec.ID] != mp {
				s.mu.Unlock()
				break
			}
			recFailedCopy := mp.mutateRecord(func(rec *store.AgentRecord) {
				rec.LastStatus = "error"
				if errorMessage != "" {
					rec.LastError = &errorMessage
				}
				rec.UpdatedAt = nowStr
			})
			s.mu.Unlock()
			turnID, _ := ev["turnId"].(string)
			mp.turns.record(turnID, turnFailed, derefOr(recFailedCopy.LastError, "Agent failed"))
			s.chief.receiveInbox(recFailedCopy, inboxEvent{Kind: "failed", TurnID: s.inboxTurnID(mp, turnID), At: nowStr})
			s.markAgentAttention(recFailedCopy.ID, AttentionReasonError, nowStr)
			recFailedCopy = mp.recordSnapshot()
			// The first prompt can both establish a native session and fail. Startup
			// persistence may have seen no handle, and no completion follows a failure.
			if nativeSessionHandle(recFailedCopy) == "" {
				s.startAgentPersistenceSync(mp)
			}
			s.broadcastSessionMsg("agent_stream", map[string]any{
				"agentId":   rec.ID,
				"provider":  rec.Provider,
				"timestamp": nowStr,
				"epoch":     s.epoch,
				"event": map[string]any{
					"type":           "turn_failed",
					"timelineEndSeq": sess.StreamSeq(),
					"provider":       rec.Provider,
					"error":          recFailedCopy.LastError,
					"turnId":         ev["turnId"],
				},
			})
			s.appendSystemErrorRow(rec, mp.session, ev)
			s.broadcastAgentUpdate(recFailedCopy)
			if s.chief != nil {
				errMsg := ""
				if recFailedCopy.LastError != nil {
					errMsg = *recFailedCopy.LastError
				}
				if errMsg == "" {
					errMsg, _ = ev["error"].(string)
				}
				s.chief.OnAgentTurnFailed(recFailedCopy, errMsg)
			}

		case "permission_requested":
			mp.turns.notify()
			// A provider reporting a permission request in its own vocabulary (the scripted provider does this;
			// pi reports through extension_ui_request). Both messages are needed for the same reason: the
			// timeline renders an inline card from agent_stream, and the modal listens for the dedicated
			// agent_permission_request. Handling only pi's shape left every other provider's modal empty.
			request, _ := ev["request"].(map[string]any)
			if request != nil {
				s.chief.receivePermission(mp, request, nowStr)
				s.broadcastSessionMsg("agent_stream", map[string]any{
					"agentId":   rec.ID,
					"provider":  rec.Provider,
					"timestamp": nowStr,
					"event": map[string]any{
						"type":     "permission_requested",
						"provider": rec.Provider,
						"request":  request,
					},
				})
				s.broadcastSessionMsg("agent_permission_request", map[string]any{
					"agentId": rec.ID,
					"request": request,
				})
				s.markAgentAttention(rec.ID, AttentionReasonPermission, nowStr)
			}

		case "permission_resolved":
			requestID, _ := ev["requestId"].(string)
			if requestID != "" {
				s.broadcastSessionMsg("agent_stream", map[string]any{
					"agentId": rec.ID, "provider": rec.Provider, "timestamp": nowStr, "event": map[string]any{
						"type": "permission_resolved", "provider": rec.Provider,
						"requestId": requestID, "resolution": ev["resolution"],
					},
				})
				s.broadcastSessionMsg("agent_permission_resolved", map[string]any{
					"agentId": rec.ID, "requestId": requestID, "resolution": ev["resolution"],
				})
				if len(sess.PendingPermissions()) == 0 {
					s.clearAgentPermissionAttention(rec.ID)
				}
			}

		case "byspace_turn_completed":
			turnID, _ := ev["turnId"].(string)
			// Drop a completion from an older turn. Pi emits one completion per turn, but a
			// second prompt can start before the first turn's event is fully processed; acting
			// on the stale one would stop showing the newer turn as running.
			if token, _ := ev["turnToken"].(string); token != "" && token != sess.TurnToken() {
				break
			}
			s.handleTurnCompleted(mp, sess, rec, turnID, nowStr)

		case "agent_end":
			if !isPi {
				turnID, _ := ev["turnId"].(string)
				// Claude, Codex and ACP clear ActiveTurn before emitting an unkeyed end.
				// A new active turn makes that event stale.
				if turnID == "" {
					latest, _ := mp.turns.lookup("")
					if active, _ := sess.ActiveTurn(); active != "" || latest.state != turnRunning {
						break
					}
					turnID = latest.id
				}
				if token, _ := ev["turnToken"].(string); token != "" && token != sess.TurnToken() {
					break
				}
				s.handleTurnCompleted(mp, sess, rec, turnID, nowStr)
			}

		case "agent_settled":
			if !isPi {
				status := sess.Status()
				provider := mp.recordSnapshot().Provider
				_, updated, persistErr := s.store.UpdateAgent(rec.ID, func(current *store.AgentRecord) bool {
					if current.Provider != provider || current.ArchivedAt != nil {
						return false
					}
					current.LastStatus = status
					current.UpdatedAt = nowStr
					return true
				})
				if persistErr != nil {
					slog.Warn("could not save settled agent state", "agentId", rec.ID, "error", persistErr)
					break
				}
				if !updated {
					break
				}
				s.mu.Lock()
				if s.agents[rec.ID] != mp {
					s.mu.Unlock()
					break
				}
				recCopy := mp.mutateRecord(func(rec *store.AgentRecord) {
					rec.LastStatus = status
					rec.UpdatedAt = nowStr
				})
				s.mu.Unlock()
				s.broadcastAgentUpdate(recCopy)
			}

		case "process_exit":
			mp.stopUsagePolling()
			reason := "provider process exited"
			if mp.session != nil {
				if detail := mp.session.LastError(); detail != "" {
					reason = detail
				}
			}
			// A provider reports this from cmd.Wait even when the daemon is the one that killed it,
			// and a session that has already been replaced reports it late. Neither is a failed turn:
			// nothing was lost, so the record, the timeline and the attention state stay as they are.
			// Failing here is what turned an empty chat red after every restart, unload, archive,
			// harness switch and daemon shutdown, and what dropped a freshly relaunched session from
			// the runtime map when the session it replaced exited late.
			s.mu.Lock()
			deliberate := mp.closing.Load()
			registered := s.agents[rec.ID] == mp
			if !registered || deliberate {
				if registered {
					// Whoever closed this session may not have dropped it, and a dead runtime must
					// not stay registered or the next prompt writes into a closed pipe.
					delete(s.agents, rec.ID)
				}
				s.mu.Unlock()
				if registered {
					s.revokeAgentMCPTokenQuietly(rec.ID)
				}
				return
			}
			turnSeq := mp.turnSeq
			provider := mp.recordSnapshot().Provider
			s.mu.Unlock()
			_, updatedExit, persistErr := s.store.UpdateAgent(rec.ID, func(current *store.AgentRecord) bool {
				if current.Provider != provider || current.ArchivedAt != nil {
					return false
				}
				current.LastStatus = "error"
				current.LastError = &reason
				current.UpdatedAt = nowStr
				return true
			})
			if persistErr != nil || !updatedExit {
				if persistErr != nil {
					slog.Warn("could not save unexpected process exit", "agentId", rec.ID, "error", persistErr)
				}
				s.mu.Lock()
				if s.agents[rec.ID] == mp {
					delete(s.agents, rec.ID)
				}
				s.mu.Unlock()
				s.revokeAgentMCPTokenQuietly(rec.ID)
				return
			}
			s.mu.Lock()
			if s.agents[rec.ID] != mp {
				s.mu.Unlock()
				return
			}
			recCopy := mp.mutateRecord(func(rec *store.AgentRecord) {
				rec.LastStatus = "error"
				rec.LastError = &reason
				rec.UpdatedAt = nowStr
			})
			delete(s.agents, rec.ID)
			s.mu.Unlock()
			s.revokeAgentMCPTokenQuietly(rec.ID)
			mp.turns.endRuntime(turnFailed, reason)
			turnKey := fmt.Sprintf("%s:seq:%d", mp.runtimeID, turnSeq)
			s.chief.receiveInbox(recCopy, inboxEvent{Kind: "interrupted", TurnID: turnKey, At: nowStr})
			s.startFinishNotification(recCopy, turnKey, finishReasonErrored)
			s.broadcastSessionMsg("agent_stream", map[string]any{
				"agentId":   rec.ID,
				"provider":  rec.Provider,
				"timestamp": nowStr,
				"event": map[string]any{
					"type":     "turn_failed",
					"provider": rec.Provider,
					"error":    reason,
				},
			})
			s.appendSystemErrorRow(rec, mp.session, map[string]any{"error": reason})
			if s.markAgentAttention(rec.ID, AttentionReasonError, nowStr) {
				if latest, err := s.store.GetAgent(rec.ID); err == nil && latest != nil {
					recCopy = *latest
				}
			}
			s.broadcastAgentUpdate(recCopy)
			if s.chief != nil {
				s.chief.OnAgentTurnFailed(recCopy, reason)
			}
		}
	})

	return mp, nil
}

func (s *Server) currentRecordSnapshot(fallback store.AgentRecord) store.AgentRecord {
	s.mu.Lock()
	mp := s.agents[fallback.ID]
	if mp != nil {
		rec := mp.recordSnapshot()
		s.mu.Unlock()
		return rec
	}
	s.mu.Unlock()
	if latest, err := s.store.GetAgent(fallback.ID); err == nil && latest != nil {
		return *latest
	}
	return fallback
}

func (s *Server) clearAgentPermissionAttention(agentID string) {
	s.mu.Lock()
	mp := s.agents[agentID]
	shouldClear := false
	if mp != nil {
		rec := mp.recordSnapshot()
		shouldClear = rec.RequiresAttention && rec.AttentionReason != nil && *rec.AttentionReason == AttentionReasonPermission
	}
	s.mu.Unlock()
	if !shouldClear {
		if rec, err := s.store.GetAgent(agentID); err == nil && rec != nil && rec.RequiresAttention && rec.AttentionReason != nil && *rec.AttentionReason == AttentionReasonPermission {
			shouldClear = true
		}
	}
	if shouldClear {
		s.clearAgentAttention(agentID)
	}
}

func (s *Server) handleTurnCompleted(mp *managedPi, sess providers.ManagedSession, rec store.AgentRecord, turnID, nowStr string) {
	defer s.beginChiefSettlement(mp, rec)()
	mp.stopUsagePolling()

	var timelineSnapshot []sdk.TimelineEntry
	if mp.recordSnapshot().ProviderHistory != nil {
		timelineSnapshot = dedupeSubmittedPrompts(visibleTimelineEntries(sess.Timeline()))
	}
	s.mu.Lock()
	if s.agents[rec.ID] != mp {
		s.mu.Unlock()
		return
	}
	turnSeq := mp.turnSeq
	baseline := mp.recordSnapshot()
	s.mu.Unlock()
	provider := baseline.Provider
	_, updated, persistErr := s.store.UpdateAgent(rec.ID, func(current *store.AgentRecord) bool {
		if current.Provider != provider || current.ArchivedAt != nil {
			return false
		}
		current.LastStatus = "idle"
		current.UpdatedAt = nowStr
		if current.ProviderHistory != nil {
			current.ProviderHistory.Snapshot = timelineSnapshot
		}
		return true
	})
	if persistErr != nil {
		slog.Warn("could not save completed agent turn", "agentId", rec.ID, "error", persistErr)
		return
	}
	if !updated {
		// A runtime registered without a durable record (shutdown/close fixture path) may
		// still establish it, but never after its owner left the runtime map.
		s.mu.Lock()
		stillLive := s.agents[rec.ID] == mp
		s.mu.Unlock()
		if !stillLive {
			slog.Warn("completed agent turn target changed", "agentId", rec.ID)
			return
		}
		candidate := baseline.Clone()
		candidate.LastStatus = "idle"
		candidate.UpdatedAt = nowStr
		if candidate.ProviderHistory != nil {
			candidate.ProviderHistory.Snapshot = timelineSnapshot
		}
		if err := s.store.UpsertAgent(candidate); err != nil {
			slog.Warn("could not save completed agent turn", "agentId", rec.ID, "error", err)
			return
		}
	}
	go s.captureFinalUsage(mp, sess)
	mp.turns.record(turnID, turnCompleted, "")
	s.mu.Lock()
	recCopy := mp.recordSnapshot()
	if s.agents[rec.ID] == mp && reflect.DeepEqual(recCopy, baseline) {
		recCopy = mp.mutateRecord(func(rec *store.AgentRecord) {
			rec.LastStatus = "idle"
			rec.UpdatedAt = nowStr
			if rec.ProviderHistory != nil {
				rec.ProviderHistory.Snapshot = timelineSnapshot
			}
		})
	}
	s.mu.Unlock()

	turnKey := strings.TrimSpace(turnID)
	if turnKey == "" {
		turnKey = fmt.Sprintf("%s:seq:%d", mp.runtimeID, turnSeq)
	}
	s.chief.receiveInbox(recCopy, inboxEvent{Kind: "completed", TurnID: turnKey, At: nowStr})
	s.startFinishNotification(recCopy, turnKey, finishReasonFinished)
	s.markAgentAttention(rec.ID, AttentionReasonFinished, nowStr)
	recCopy = mp.recordSnapshot()
	s.startAgentPersistenceSync(mp)
	s.markPiSessionBaseline(mp)

	event := map[string]any{
		"type":           "turn_completed",
		"timelineEndSeq": sess.StreamSeq(),
		"provider":       rec.Provider,
	}
	if turnID != "" || s.recordIsPiBacked(rec) {
		event["turnId"] = turnID
	}
	s.broadcastSessionMsg("agent_stream", map[string]any{
		"agentId":   rec.ID,
		"provider":  rec.Provider,
		"timestamp": nowStr,
		"epoch":     s.epoch,
		"event":     event,
	})
	s.broadcastAgentUpdate(recCopy)
	if s.chief != nil {
		finalText := ""
		if sess != nil {
			finalText = sess.LastAssistantText()
		}
		s.chief.OnAgentTurnCompleted(recCopy, finalText)
	}
}

func (s *Server) registerAgentPersistence() bool {
	s.agentPersistenceMu.Lock()
	defer s.agentPersistenceMu.Unlock()
	if s.agentPersistenceClosing {
		return false
	}
	s.agentPersistence.Add(1)
	return true
}

// registerBackgroundGoroutine registers one goroutine on bgWg and reports whether it may start. It
// returns false once Close has closed the gate: Close waits on bgWg, and a WaitGroup Add that runs
// concurrently with that Wait is a data race the runtime can panic on. The caller owns the matching
// bgWg.Done.
func (s *Server) registerBackgroundGoroutine() bool {
	s.bgSpawnMu.Lock()
	defer s.bgSpawnMu.Unlock()
	if s.bgSpawnClosing {
		return false
	}
	s.bgWg.Add(1)
	return true
}

func (s *Server) startChiefEventTask(fn func()) {
	if !s.registerAgentPersistence() {
		return
	}
	go func() {
		defer s.agentPersistence.Done()
		fn()
	}()
}

func (s *Server) startInitialAgentPersistenceSync(mp *managedPi) {
	if !s.registerAgentPersistence() {
		return
	}
	s.launchInitialAgentPersistenceSync(mp)
}

// launchInitialAgentPersistenceSync uses the registration made with the session-map insertion.
func (s *Server) launchInitialAgentPersistenceSync(mp *managedPi) {
	sess := mp.session
	// Deferred slightly: the startup sync asks pi for its state, and pi does not answer
	// before its runtime is listening. Sending it immediately left the stdio queue stuck
	// and the agent never produced a turn.
	go func() {
		defer s.agentPersistence.Done()
		for i := 0; i < 100; i++ {
			if ready, ok := sess.(interface{ Ready() bool }); !ok || ready.Ready() {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		s.syncPiPersistence(mp)
	}()
}

func (s *Server) startAgentPersistenceSync(mp *managedPi) {
	if !s.registerAgentPersistence() {
		return
	}
	go func() {
		defer s.agentPersistence.Done()
		s.syncPiPersistence(mp)
	}()
}

func (s *Server) syncPiPersistence(mp *managedPi) {
	if err := s.syncPiPersistenceChecked(mp); err != nil {
		slog.Warn("could not save agent persistence state", "agentId", mp.recordSnapshot().ID, "error", err)
	}
}

func samePersistenceIdentity(a, b *store.AgentPersistenceHandle) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a.Provider != b.Provider || a.SessionID != b.SessionID {
		return false
	}
	return reflect.DeepEqual(a.NativeHandle, b.NativeHandle)
}

func (s *Server) syncPiPersistenceChecked(mp *managedPi) error {
	if mp == nil || mp.session == nil {
		return nil
	}
	sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer scancel()
	st, err := mp.session.GetState(sctx)
	if err != nil {
		return err
	}
	if st == nil || (st.SessionID == "" && st.SessionFile == "") {
		return nil
	}
	sid := st.SessionID
	if sid == "" && st.SessionFile != "" {
		sid = st.SessionFile
	}
	// NativeHandle is what a relaunch hands back to the provider. Pi resumes by session file; a
	// CLI whose only handle is a session id (Claude's --resume) keeps the id, or a restart would
	// start a fresh conversation instead of continuing this one.
	handle := any(st.SessionFile)
	if st.SessionFile == "" && st.SessionID != "" {
		handle = st.SessionID
	}
	nativeIdentity := hasNativePersistenceIdentity(mp.session)
	observedCapabilities := s.agentCapabilities(mp.recordSnapshot(), mp.session)
	if !nativeIdentity && st.SessionFile != "" {
		mp.setPiSessionBaseline(st.SessionFile)
	}
	// A failed create can discard the agent while GetState is in flight. Check liveness before
	// writing; the compare-and-write below refuses a record that changed or disappeared, so a
	// background sync cannot recreate a deleted or archived agent.
	s.mu.Lock()
	rec := mp.recordSnapshot()
	if s.agents[rec.ID] != mp || (mp.closing.Load() && !s.closing) {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()

	if nativeIdentity {
		proposed := rec
		proposed.Persistence = &store.AgentPersistenceHandle{Provider: rec.Provider, SessionID: sid, NativeHandle: handle}
		if !nativePersistenceMatches(mp.session, proposed) ||
			(rec.Persistence != nil && !nativePersistenceMatches(mp.session, rec)) {
			return errors.New("native persistence does not match the owned runtime")
		}
		newHandle := &store.AgentPersistenceHandle{Provider: rec.Provider, SessionID: sid, NativeHandle: handle}
		saved, updated, err := s.store.UpdateAgent(rec.ID, func(current *store.AgentRecord) bool {
			if current.Provider != rec.Provider || current.ArchivedAt != nil {
				return false
			}
			if rec.Persistence != nil && current.Persistence == nil {
				return false
			}
			if current.Persistence != nil &&
				!samePersistenceIdentity(current.Persistence, rec.Persistence) &&
				!samePersistenceIdentity(current.Persistence, newHandle) {
				return false
			}
			metadata := map[string]any(nil)
			if current.Persistence != nil {
				metadata = current.Persistence.Metadata
			}
			current.CapabilitySnapshot = &observedCapabilities
			current.Persistence = &store.AgentPersistenceHandle{Provider: rec.Provider, SessionID: sid, NativeHandle: handle, Metadata: metadata}
			return true
		})
		if err != nil {
			return err
		}
		if !updated {
			return errors.New("native persistence record changed or is no longer live")
		}
		s.mu.Lock()
		if s.agents[rec.ID] == mp && (!mp.closing.Load() || s.closing) {
			savedCopy := saved.Clone()
			mp.mutateRecord(func(live *store.AgentRecord) {
				live.CapabilitySnapshot = savedCopy.CapabilitySnapshot
				if samePersistenceIdentity(live.Persistence, rec.Persistence) {
					live.Persistence = savedCopy.Persistence
				}
			})
		}
		s.mu.Unlock()
		return nil
	}

	provider := strings.TrimSpace(rec.Provider)
	handleValue := handle
	sidValue := sid
	var existingMeta map[string]any
	if prev := rec.Persistence; prev != nil {
		if provider == "" {
			provider = strings.TrimSpace(prev.Provider)
		}
		preserveDurablePi := s.recordIsPiBacked(rec) && st.SessionFile == ""
		if preserveDurablePi {
			if existingHandle, ok := prev.NativeHandle.(string); ok && existingHandle != "" {
				handleValue = existingHandle
			}
			if prev.SessionID != "" {
				sidValue = prev.SessionID
			}
		} else {
			if handleValue == nil || handleValue == "" {
				handleValue = prev.NativeHandle
			}
			if sidValue == "" {
				sidValue = prev.SessionID
			}
		}
		existingMeta = prev.Metadata
	}
	if provider == "" {
		provider = "pi"
	}
	newPersistence := &store.AgentPersistenceHandle{
		Provider:     provider,
		SessionID:    sidValue,
		NativeHandle: handleValue,
		Metadata:     existingMeta,
	}
	var timelineRows []sdk.TimelineEntry
	if rec.ProviderHistory != nil {
		timelineRows = dedupeSubmittedPrompts(visibleTimelineEntries(mp.session.Timeline()))
	}
	historyPersisted := false
	saved, updated, err := s.store.UpdateAgent(rec.ID, func(current *store.AgentRecord) bool {
		if current.Provider != rec.Provider || current.ArchivedAt != nil {
			return false
		}
		if rec.Persistence != nil && current.Persistence == nil {
			return false
		}
		if current.Persistence != nil &&
			!samePersistenceIdentity(current.Persistence, rec.Persistence) &&
			!samePersistenceIdentity(current.Persistence, newPersistence) {
			return false
		}
		current.CapabilitySnapshot = &observedCapabilities
		if rec.ProviderHistory != nil && current.ProviderHistory != nil &&
			reflect.DeepEqual(current.ProviderHistory, rec.ProviderHistory) {
			current.ProviderHistory.Snapshot = timelineRows
			historyPersisted = true
		}
		metadata := existingMeta
		if current.Persistence != nil {
			metadata = current.Persistence.Metadata
		}
		current.Persistence = &store.AgentPersistenceHandle{
			Provider:     provider,
			SessionID:    sidValue,
			NativeHandle: handleValue,
			Metadata:     metadata,
		}
		return true
	})
	if err != nil {
		return err
	}
	if !updated {
		// A runtime registered without a durable record (daemon shutdown/close paths) may
		// still establish it, but never after its owner left or the server is closing it
		// as a discarded runtime.
		s.mu.Lock()
		stillLive := s.agents[rec.ID] == mp && (!mp.closing.Load() || s.closing)
		s.mu.Unlock()
		if !stillLive {
			return nil
		}
		candidate := rec.Clone()
		candidate.CapabilitySnapshot = &observedCapabilities
		candidate.Persistence = &store.AgentPersistenceHandle{
			Provider:     provider,
			SessionID:    sidValue,
			NativeHandle: handleValue,
			Metadata:     existingMeta,
		}
		if candidate.ProviderHistory != nil {
			candidate.ProviderHistory.Snapshot = timelineRows
		}
		if err := s.store.UpsertAgent(candidate); err != nil {
			return err
		}
		saved = &candidate
		historyPersisted = rec.ProviderHistory != nil
	}
	s.mu.Lock()
	if s.agents[rec.ID] == mp && (!mp.closing.Load() || s.closing) {
		savedCopy := saved.Clone()
		mp.mutateRecord(func(live *store.AgentRecord) {
			live.CapabilitySnapshot = savedCopy.CapabilitySnapshot
			if samePersistenceIdentity(live.Persistence, rec.Persistence) {
				live.Persistence = savedCopy.Persistence
			}
			if historyPersisted && live.ProviderHistory != nil &&
				rec.ProviderHistory != nil && reflect.DeepEqual(live.ProviderHistory, rec.ProviderHistory) {
				live.ProviderHistory.Snapshot = timelineRows
			}
		})
	}
	s.mu.Unlock()
	return nil
}

func (s *Server) broadcastAgentUpdate(rec store.AgentRecord) {
	if isClientHiddenAgent(rec) {
		return
	}
	if rec.WorkspaceID != "" && (rec.LastStatus != "idle" || rec.RequiresAttention || rec.ArchivedAt != nil) {
		s.clearPendingInitialAgent(rec.WorkspaceID)
	}
	// The sidebar groups workspaces by an aggregate of their agents' buckets, and the descriptor
	// only carries that aggregate. Publishing after the agent snapshot keeps the two consistent for
	// whoever listens to both, and this is the one funnel every agent state change goes through.
	//
	// Agent first is not cosmetic: a client's auto-clear watches the agent snapshot, while the
	// sidebar row watches the workspace descriptor. Publishing the descriptor first let the row
	// show attention before the agent did, so a user who left immediately cleared nothing and the
	// row stayed attention (the CI sidebar-workspace-mark-unread flake).
	entry := map[string]any{
		"agent":   s.buildAgentSnapshotPayload(rec),
		"project": s.buildProjectPlacementForRecord(rec),
	}
	s.broadcastDirectoryUpdate("agent_update", func(includeSequence bool) map[string]any {
		payload := map[string]any{"kind": "upsert", "agent": entry["agent"], "project": entry["project"]}
		return s.directory.SequenceAgentUpdate(payload, entry, rec.ID, includeSequence)
	})
	s.publishWorkspaceStatusChanges()
}

func (s *Server) broadcastSessionMsg(msgType string, payload any) {
	// agent_stream is the only per-agent firehose: every turn's tokens, tool rows and status
	// transitions for every agent. Each socket receives streams only for the timelines in its
	// explicit subscription set. Other message types stay unconditional.
	var agentID string
	if msgType == "agent_stream" {
		if fields, ok := payload.(map[string]any); ok {
			agentID, _ = fields["agentId"].(string)
		}
	}

	s.mu.Lock()
	sinks := make([]frameSink, 0, len(s.connections)+len(s.mcpCaptureSinks))
	hasRelaySink := false
	for sink, handshaked := range s.connections {
		if !handshaked {
			continue
		}
		if agentID != "" && !s.timelineViews[sink][agentID] {
			continue
		}
		sinks = append(sinks, sink)
		if s.isRelaySinkLocked(sink) {
			hasRelaySink = true
		}
	}
	for sink := range s.mcpCaptureSinks {
		if _, already := s.connections[sink]; already {
			continue
		}
		sinks = append(sinks, sink)
	}
	s.mu.Unlock()

	ctx := context.Background()
	for _, sink := range sinks {
		_ = s.sendSessionMsg(ctx, sink, msgType, payload)
	}
	if s.metrics != nil {
		// Sampled per sink, like Node's recordOutboundMessage(message, bufferedAmount): a slow
		// client is only visible through the backlog on the socket that is actually behind.
		buffered := int64(0)
		if len(sinks) > 0 {
			buffered, _ = sinkBuffered(sinks[len(sinks)-1])
		}
		s.metrics.recordOutbound(msgType, payload, buffered)
		if hasRelaySink {
			s.metrics.recordRelayOutbound(msgType)
		}
	}
}

func (s *Server) getAgentPayload(agentID string) any {
	s.mu.Lock()
	mp, ok := s.agents[agentID]
	s.mu.Unlock()
	if ok {
		rec := mp.mutateRecord(func(rec *store.AgentRecord) {
			rec.LastStatus = resolveAgentStatus(rec.LastStatus, mp.session.Status())
		})
		return s.buildAgentSnapshotPayload(rec)
	}
	rec, err := s.store.GetAgent(agentID)
	if err != nil || rec == nil {
		return nil
	}
	return s.buildAgentSnapshotPayload(*rec)
}

// resolveAgentStatus picks the status to report for an agent, given the daemon's own record and the
// provider session's live state.
//
// "error" is daemon-owned: it says the last turn failed and nothing has run since. No provider
// session models it — a session tears the failed turn down and reports "idle" — so reading the
// session alone erases the failure and the agent looks merely finished. The daemon's error therefore
// outranks a session that has gone idle, and stands until the next turn starts: turn_started writes
// "running" over it, and a session that is itself running (a new turn already underway) wins outright.
func resolveAgentStatus(lastStatus, sessionStatus string) string {
	if lastStatus == "error" && (sessionStatus == "idle" || sessionStatus == "") {
		return "error"
	}
	return sessionStatus
}

func providerModePayloads(modes []providers.ModeDefinition) []map[string]any {
	out := make([]map[string]any, 0, len(modes))
	for _, mode := range modes {
		row := map[string]any{"id": mode.ID, "label": mode.Label}
		if mode.Description != "" {
			row["description"] = mode.Description
		}
		if mode.Icon != "" {
			row["icon"] = mode.Icon
		}
		if mode.ColorTier != "" {
			row["colorTier"] = mode.ColorTier
		}
		if mode.PermissionTier != "" {
			row["permissionTier"] = mode.PermissionTier
		}
		if mode.IsUnattended {
			row["isUnattended"] = true
		}
		out = append(out, row)
	}
	return out
}

func (s *Server) agentModeDefinitions(rec store.AgentRecord, observed []providers.ModeDefinition) []providers.ModeDefinition {
	s.mu.Lock()
	mp := s.agents[rec.ID]
	s.mu.Unlock()
	if mp != nil {
		if session, ok := mp.session.(interface {
			ModeDefinitions() []providers.ModeDefinition
		}); ok {
			if modes := session.ModeDefinitions(); modes != nil {
				return modes
			}
		}
	}
	if observed != nil {
		return observed
	}
	modes := providers.ResolveProviderSpecWithConfig(rec.Provider, s.providerConfigFor(rec.Provider)).Modes
	if modes == nil {
		return []providers.ModeDefinition{}
	}
	return modes
}

func (s *Server) agentFeatureDefinitions(rec store.AgentRecord) []providers.FeatureDefinition {
	providerConfig := s.providerConfigFor(rec.Provider)
	spec := providers.ResolveProviderSpecWithConfig(rec.Provider, providerConfig)
	s.mu.Lock()
	mp := s.agents[rec.ID]
	s.mu.Unlock()
	if mp != nil {
		if session, ok := mp.session.(interface {
			FeatureDefinitions() []providers.FeatureDefinition
		}); ok {
			features := session.FeatureDefinitions()
			if source, ok := mp.session.(interface{ EffectiveFeatureValues() map[string]any }); ok {
				features = providers.FeaturesWithValues(features, source.EffectiveFeatureValues())
			}
			return features
		}
	}
	features := spec.Features
	if spec.Protocol == "codex-rpc" {
		model := ""
		if rec.Config != nil {
			model = derefOr(rec.Config.Model, "")
		}
		features = providers.ProviderFeaturesForModelSpec(spec, rec.Provider, model, s.providerModelsFromCatalog(rec.Provider, rec.Cwd))
	}
	options, err := providers.EffectiveProviderOptions(rec.Provider, providerConfig, providerOptionsOf(rec))
	if err != nil {
		return features
	}
	values := providers.EffectiveProviderFeatureValues(spec, options, featureValuesOf(rec), providerOptionsOf(rec))
	return providers.FeaturesWithValues(features, values)
}

func (s *Server) buildAgentSnapshotPayload(rec store.AgentRecord) map[string]any {
	status := rec.LastStatus
	pendingPerms := []map[string]any{}
	var activeTurn any
	var session providers.ManagedSession
	s.mu.Lock()
	if mp, ok := s.agents[rec.ID]; ok && mp.session != nil {
		session = mp.session
	}
	s.mu.Unlock()
	if session != nil {
		status = resolveAgentStatus(rec.LastStatus, session.Status())
		if pending := session.PendingPermissions(); pending != nil {
			pendingPerms = pending
		}
		if tid, startedAt := session.ActiveTurn(); tid != "" && status == "running" {
			var sa any
			if startedAt != "" {
				sa = startedAt
			}
			activeTurn = map[string]any{
				"turnId":    tid,
				"startedAt": sa,
			}
		}
	}
	if status == "" {
		status = "closed"
	}

	var model, thinking, modeID any
	if rec.Config != nil {
		model = rec.Config.Model
		thinking = rec.Config.ThinkingOptionID
		modeID = rec.Config.ModeID
	}

	labels := rec.Labels
	if labels == nil {
		labels = map[string]string{}
	}

	observedCapabilities := s.agentCapabilities(rec, session)
	caps := observedCapabilities.Capabilities
	availableModes := observedCapabilities.Modes
	if availableModes == nil {
		availableModes = []providers.ModeDefinition{}
	}
	features := s.agentFeatureDefinitions(rec)

	payload := map[string]any{
		"id":               rec.ID,
		"provider":         rec.Provider,
		"cwd":              rec.Cwd,
		"workspaceId":      rec.WorkspaceID,
		"model":            model,
		"thinkingOptionId": thinking,
		// The effective value is what the provider actually runs at, which may differ from the
		// configured one: a provider that does not support the requested level falls back, and the
		// runtime reports what it settled on. Showing the configured value claims a level the model
		// is not using. Ported from resolveEffectiveThinkingOptionId: runtime wins, configured is the
		// fallback.
		"effectiveThinkingOptionId": effectiveThinkingOptionID(rec, thinking),
		"createdAt":                 rec.CreatedAt,
		"updatedAt":                 rec.UpdatedAt,
		"lastUserMessageAt":         rec.LastUserMessageAt,
		// "When did this agent last do work" — distinct from updatedAt, which a rename moves.
		"lastActivityAt": lastActivityOf(rec),
		"status":         status,
		"activeTurn":     activeTurn,
		"capabilities": map[string]any{
			"supportsStreaming":          caps.SupportsStreaming,
			"supportsSessionPersistence": caps.SupportsSessionPersistence,
			"supportsSessionListing":     caps.SupportsSessionListing,
			"supportsDynamicModes":       caps.SupportsDynamicModes && len(availableModes) > 0,
			"supportsMcpServers":         caps.SupportsMcpServers,
			"supportsReasoningStream":    caps.SupportsReasoningStream,
			"supportsToolInvocations":    caps.SupportsToolInvocations,
			// A capability is a promise the client renders a button from; claiming it everywhere made
			// Rewind appear for providers that cannot do it, and pressing it fails.
			"supportsRewindConversation": observedCapabilities.RewindConversation,
			"supportsRewindFiles":        observedCapabilities.RewindFiles,
			"supportsRewindBoth":         observedCapabilities.RewindBoth,
			"canCancel":                  caps.CanCancel,
			"canSelectModel":             caps.CanSelectModel,
			"canSelectThinking":          caps.CanSelectThinking,
			"supportsImages":             caps.SupportsImages,
			"supportsAttachments":        caps.SupportsAttachments,
			"supportsNativeArchive":      caps.SupportsNativeArchive,
			"supportsHistoryImport":      caps.SupportsHistoryImport,
			"supportsNativeSubagents":    caps.SupportsNativeSubagents,
		},
		"currentModeId":      modeID,
		"availableModes":     s.agentModeDefinitions(rec, availableModes),
		"pendingPermissions": pendingPerms,
		"persistence":        rec.Persistence,
		"title":              rec.Title,
		"labels":             labels,
		"archivedAt":         rec.ArchivedAt,
		"requiresAttention":  rec.RequiresAttention,
		"attentionReason":    rec.AttentionReason,
		"attentionTimestamp": rec.AttentionTimestamp,
	}
	if h := rec.ProviderHistory; h != nil && h.ContextPending && h.ContextAttemptID != "" {
		payload["handoffRecovery"] = map[string]any{
			"attemptId": h.ContextAttemptID,
			"provider":  rec.Provider,
			"sessionId": handoffPersistenceID(rec),
		}
	}
	if rec.Background {
		payload["background"] = true
	}
	// features, runtimeInfo and lastError are optional, not nullable, in
	// AgentSnapshotPayloadSchema: emitting null fails the whole response, so they are added
	// only when they carry a value. Explicit empty feature inventories remain [].
	if features != nil {
		payload["features"] = features
	}
	if options := providerOptionsOf(rec); options != nil {
		payload["providerOptions"] = options
	}
	if rec.RuntimeInfo != nil {
		payload["runtimeInfo"] = rec.RuntimeInfo
	}
	if rec.LastError != nil && strings.TrimSpace(*rec.LastError) != "" {
		payload["lastError"] = *rec.LastError
	}
	// lastUsage is optional (not nullable) in AgentSnapshotPayloadSchema: emitting null fails
	// validation, so the key is omitted until the provider reports something.
	if rec.Usage != nil {
		payload["lastUsage"] = rec.Usage
	}
	return payload
}

func (s *Server) buildProjectPlacementForRecord(rec store.AgentRecord) map[string]any {
	projects, _ := s.store.ListProjects()
	workspaces, _ := s.store.ListWorkspaces()
	prjByID := make(map[string]store.ProjectRecord, len(projects))
	for _, p := range projects {
		prjByID[p.ProjectID] = p
	}
	wsByID := make(map[string]store.WorkspaceRecord, len(workspaces))
	for _, w := range workspaces {
		wsByID[w.WorkspaceID] = w
	}
	projKey := rec.Cwd
	projName := filepath.Base(rec.Cwd)
	wsName := projName
	var branch any
	if ws, ok := wsByID[rec.WorkspaceID]; ok {
		if ws.Branch != nil {
			branch = *ws.Branch
		}
		var matchedPrj store.ProjectRecord
		hasPrj := false
		if prj, ok := prjByID[ws.ProjectID]; ok {
			matchedPrj = prj
			hasPrj = true
			// The agent placement carries the project id, not the cross-host grouping key. The two
			// are different things under the same wire name: the sidebar joins on projectKey from
			// the workspace descriptor, while the fork flow reads this field back as a project id
			// to open a new workspace against it, and a grouping key is not an id.
			projKey = prj.ProjectID
			projName = prj.DisplayName
			if prj.CustomName != nil && strings.TrimSpace(*prj.CustomName) != "" {
				projName = strings.TrimSpace(*prj.CustomName)
			}
		}
		if hasPrj {
			wsName = deriveWorkspaceDescriptorName(ws, projName, matchedPrj.Kind, ws.Kind)
		} else if b, ok := branch.(string); ok && strings.TrimSpace(b) != "" && !strings.EqualFold(strings.TrimSpace(b), "HEAD") {
			wsName = strings.TrimSpace(b)
		} else {
			wsName = ws.DisplayName
		}
	}
	isGit := false
	isBySpaceOwned := false
	var mainRepoRoot *string
	if ws, ok := wsByID[rec.WorkspaceID]; ok {
		isGit = !isHomeWorkspaceRecord(ws)
		isBySpaceOwned = ws.IsBySpaceOwnedWorktree
		mainRepoRoot = ws.MainRepoRoot
	}
	return map[string]any{
		"projectKey":    projKey,
		"projectName":   projName,
		"workspaceName": wsName,
		"checkout":      buildProjectCheckoutPayload(rec.Cwd, isGit, branchPtr(branch), isBySpaceOwned, mainRepoRoot),
	}
}

// projectDescriptor is the project descriptor with its icon revision. The revision names the bytes
// the project renders with (custom or found in the repository), so a client caches each icon once
// and refetches only when the revision changes; it is recorded for project.icon.get (Node's
// buildProjectDescriptor and ProjectIconReader).
func (s *Server) projectDescriptor(p store.ProjectRecord) map[string]any {
	snapshot := s.store.ProjectIconSnapshot(p)
	s.projectIcons.Store(p.ProjectID, snapshot)
	return buildProjectDescriptor(p, snapshot.Revision)
}

// projectIcon is the icon behind the revision last sent for the project, read fresh when none was.
func (s *Server) projectIcon(p store.ProjectRecord) *projecticon.Icon {
	if cached, ok := s.projectIcons.Load(p.ProjectID); ok {
		return cached.(store.ProjectIconSnapshot).Icon
	}
	snapshot := s.store.ProjectIconSnapshot(p)
	s.projectIcons.Store(p.ProjectID, snapshot)
	return snapshot.Icon
}

func buildProjectDescriptor(p store.ProjectRecord, iconRevision string) map[string]any {
	displayName := p.DisplayName
	if p.CustomName != nil && strings.TrimSpace(*p.CustomName) != "" {
		displayName = strings.TrimSpace(*p.CustomName)
	}
	projectKind := p.Kind
	if projectKind != "git" && projectKind != "non_git" && projectKind != "directory" {
		projectKind = "git"
	}
	out := map[string]any{
		"projectId":                 p.ProjectID,
		"projectDisplayName":        displayName,
		"projectCustomName":         p.CustomName,
		"projectCustomIconRevision": p.CustomIconRevision,
		"projectRootPath":           p.RootPath,
		"projectKind":               projectKind,
		"projectIconRevision":       iconRevision,
		// No syncSeq here: the directory service stamps it, and only for a read that carried a
		// cursor. A descriptor on its own (a create response, an announcement to a client that never
		// sent one) must not claim a cursor position — two clients would then disagree about the same
		// row, and the one that never asked for sequences would skip the next delta.
	}
	if p.ProjectKey != nil {
		out["projectKey"] = *p.ProjectKey
	}
	return out
}

func deriveWorkspaceDescriptorName(ws store.WorkspaceRecord, projectDisplayName, projectKind, workspaceKind string) string {
	return deriveWorkspaceDescriptorNameWithMissing(ws, projectDisplayName, projectKind, workspaceKind, isWorktreeCheckoutMissing(ws))
}

func deriveWorkspaceDescriptorNameWithMissing(ws store.WorkspaceRecord, projectDisplayName, projectKind, workspaceKind string, checkoutMissing bool) string {
	if ws.Title != nil {
		if title := strings.TrimSpace(*ws.Title); title != "" {
			return title
		}
	}
	if isHomeWorkspaceRecord(ws) {
		return store.HomeWorkspaceTitle
	}
	if checkoutMissing {
		if slug := filepath.Base(filepath.Clean(ws.Cwd)); slug != "" && slug != "." {
			return slug
		}
	}
	if projectKind == "git" && workspaceKind != "directory" {
		if ws.Branch != nil {
			if branch := strings.TrimSpace(*ws.Branch); branch != "" && !strings.EqualFold(branch, "HEAD") {
				return branch
			}
		}
		if strings.TrimSpace(ws.DisplayName) != "" {
			return strings.TrimSpace(ws.DisplayName)
		}
	}
	if trimmed := strings.TrimSpace(projectDisplayName); trimmed != "" {
		return trimmed
	}
	return ws.DisplayName
}

func buildWorkspaceDescriptor(ws store.WorkspaceRecord, prj store.ProjectRecord) map[string]any {
	return buildWorkspaceDescriptorWithMissing(ws, prj, isWorktreeCheckoutMissing(ws))
}

func buildWorkspaceDescriptorWithMissing(ws store.WorkspaceRecord, prj store.ProjectRecord, checkoutMissing bool) map[string]any {
	projectDisplayName := prj.DisplayName
	if prj.CustomName != nil && strings.TrimSpace(*prj.CustomName) != "" {
		projectDisplayName = strings.TrimSpace(*prj.CustomName)
	}
	projectKind := prj.Kind
	if projectKind != "git" && projectKind != "non_git" && projectKind != "directory" {
		projectKind = "git"
	}
	workspaceKind := ws.Kind
	switch workspaceKind {
	case "directory", "local_checkout", "worktree":
	default:
		workspaceKind = "local_checkout"
	}
	if checkoutMissing {
		workspaceKind = "worktree"
	}
	// Optional, not nullable: the client reads a missing `labels` as "no labels" and an empty
	// array as a value it has to keep, so a workspace that just lost its last label would render
	// an empty field instead of dropping it.
	var labels []string
	if len(ws.Labels) > 0 {
		labels = ws.Labels
	}
	for _, lbl := range labels {
		if lbl == store.HomeWorkspaceLabel {
			projectKind = "non_git"
			workspaceKind = "directory"
			break
		}
	}
	name := deriveWorkspaceDescriptorNameWithMissing(ws, projectDisplayName, projectKind, workspaceKind, checkoutMissing)
	var gitRuntime any
	if !checkoutMissing && workspaceKind != "directory" && projectKind == "git" {
		gitRuntime = map[string]any{
			"currentBranch":          ws.Branch,
			"defaultBranch":          nil,
			"upstreamRef":            nil,
			"remoteUrl":              nil,
			"isBySpaceOwnedWorktree": ws.IsBySpaceOwnedWorktree,
			"isDirty":                false,
			"aheadBehind":            nil,
			"aheadOfOrigin":          nil,
			"behindOfOrigin":         nil,
		}
	}
	out := map[string]any{
		"id":                        ws.WorkspaceID,
		"projectId":                 prj.ProjectID,
		"projectDisplayName":        projectDisplayName,
		"projectCustomName":         prj.CustomName,
		"projectCustomIconRevision": prj.CustomIconRevision,
		"projectRootPath":           prj.RootPath,
		"workspaceDirectory":        ws.Cwd,
		"projectKind":               projectKind,
		"workspaceKind":             workspaceKind,
		"name":                      name,
		"pinnedAt":                  ws.PinnedAt,
		"archivingAt":               nil,
		// Overwritten by workspaceDescriptor with the aggregate of this workspace's agents; a
		// bare descriptor (one that no agent lookup has run for) is correctly idle.
		"status":          "done",
		"statusEnteredAt": nil,
		"activityAt":      nil,
		"diffStat":        nil,
		"scripts":         []any{},
		"gitRuntime":      gitRuntime,
		"githubRuntime":   nil,
		"project": map[string]any{
			"projectKey":    projectIdentityKey(prj),
			"projectName":   projectDisplayName,
			"workspaceName": name,
			"checkout": buildProjectCheckoutPayload(
				ws.Cwd,
				projectKind == "git" && workspaceKind != "directory",
				ws.Branch,
				ws.IsBySpaceOwnedWorktree,
				ws.MainRepoRoot,
			),
		},
	}
	if len(labels) > 0 {
		out["labels"] = labels
	}
	if ws.IsBySpaceOwnedWorktree {
		out["worktreeSlug"] = filepath.Base(ws.Cwd)
	}
	return out
}

// appendAttachmentHints materializes non-image composer attachments as text references
// so the model can read them from disk; oversized images ride the same path.
//
// Attachments marked `contextKind: "chat_history"` are placed BEFORE the user's text, not after.
// They are the conversation the user is referring to ("continue that thread"), and the
// instruction that follows only makes sense once the history is in context. Ported from
// buildAgentPrompt, which orders the blocks the same way.
type promptAttachment struct {
	Type        string `json:"type"`
	ContextKind string `json:"contextKind"`
	FileName    string `json:"fileName"`
	Path        string `json:"path"`
	MimeType    string `json:"mimeType"`
	Data        string `json:"data"`
	// The forge attachment fields. Without these, pointing the composer at a PR or a review sent the
	// model nothing: the client supplied the title, number and body and the daemon dropped them.
	Forge       string `json:"forge"`
	Number      int    `json:"number"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	Body        string `json:"body"`
	ProjectPath string `json:"projectPath"`
	BaseRefName string `json:"baseRefName"`
	HeadRefName string `json:"headRefName"`
	ReviewMode  string `json:"mode"`
	Cwd         string `json:"cwd"`
	BaseRef     string `json:"baseRef"`
	Text        string `json:"text"`
	Size        int    `json:"size"`
	Comments    []struct {
		FilePath   string `json:"filePath"`
		Side       string `json:"side"`
		LineNumber int    `json:"lineNumber"`
		Body       string `json:"body"`
		Context    struct {
			HunkHeader string `json:"hunkHeader"`
			TargetLine struct {
				OldLineNumber *int   `json:"oldLineNumber"`
				NewLineNumber *int   `json:"newLineNumber"`
				Type          string `json:"type"`
				Content       string `json:"content"`
			} `json:"targetLine"`
			Lines []struct {
				OldLineNumber *int   `json:"oldLineNumber"`
				NewLineNumber *int   `json:"newLineNumber"`
				Type          string `json:"type"`
				Content       string `json:"content"`
			} `json:"lines"`
		} `json:"context"`
	} `json:"comments"`
}

func appendAttachmentHints(text string, attachments []promptAttachment) string {
	if len(attachments) == 0 {
		return text
	}
	historyLines := make([]string, 0, 2)
	otherLines := make([]string, 0, len(attachments))
	for _, att := range attachments {
		isHistory := strings.TrimSpace(att.ContextKind) == "chat_history"
		if isHistory {
			// The forked history is submitted as one text block whose body already carries the
			// transcript. Wrapping it in an attachment hint would put a "[Chat history]" line in
			// front of the prompt, and the panel looks for the history title on the user row.
			if history := strings.TrimSpace(att.Text); history != "" {
				historyLines = append(historyLines, history)
				continue
			}
		}
		name := strings.TrimSpace(att.FileName)
		if name == "" {
			name = filepath.Base(att.Path)
		}
		if name == "" || name == "." {
			name = "attachment"
		}
		// Each attachment type has its own rendering; a forge link and an uploaded file are not the
		// same kind of thing to a model, and flattening them to "[Attached file]" loses the PR body
		// and the review's diff context entirely.
		line := renderAttachment(att, name)
		if line == "" {
			continue
		}
		if isHistory {
			historyLines = append(historyLines, line)
		} else {
			otherLines = append(otherLines, line)
		}
	}
	if len(historyLines) == 0 && len(otherLines) == 0 {
		return text
	}

	parts := make([]string, 0, 3)
	if len(historyLines) > 0 {
		parts = append(parts, strings.Join(historyLines, "\n"))
	}
	if trimmed := strings.TrimSpace(text); trimmed != "" {
		parts = append(parts, trimmed)
	}
	if len(otherLines) > 0 {
		parts = append(parts, strings.Join(otherLines, "\n"))
	}
	return strings.Join(parts, "\n\n")
}

// newMessageID generates a message id for a user_message that arrived without one.
func newMessageID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "msg_" + hex.EncodeToString(b[:])
}

// newAgentID returns a random (version 4) UUID, as Node's agent manager does (randomUUID). The
// protocol relies on it: a schedule's agent target and each run's agentId are validated as GUIDs,
// so an id of another shape makes the client reject every schedule response that names the agent.
func newAgentID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// sendSessionMsg is the single session-message send path. Scoped sinks get outbound events and
// directory entries filtered to their session scope; unscoped sockets receive the payload untouched.
func (s *Server) sendSessionMsg(ctx context.Context, sink frameSink, msgType string, payload any) error {
	filtered, ok := s.scopeOutboundMessage(sink, msgType, payload)
	if !ok {
		return nil
	}
	return writeSessionMsg(ctx, sink, msgType, filtered)
}

func writeSessionMsg(ctx context.Context, sink frameSink, msgType string, payload any) error {
	return sendJSON(ctx, sink, map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":    msgType,
			"payload": payload,
		},
	})
}

func sendJSON(ctx context.Context, sink frameSink, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return sink.SendText(ctx, string(b))
}

// branchPtr narrows an `any` branch value back to a *string for the checkout payload builder.
func branchPtr(v any) *string {
	if str, ok := v.(string); ok {
		return &str
	}
	return nil
}

// isHomeWorkspaceRecord reports whether the workspace carries the daemon-owned home label.
func isHomeWorkspaceRecord(ws store.WorkspaceRecord) bool {
	for _, lbl := range ws.Labels {
		if lbl == store.HomeWorkspaceLabel {
			return true
		}
	}
	return false
}

// buildProjectCheckoutPayload renders the `project.checkout` discriminated union exactly as
// ProjectCheckoutLitePayloadSchema demands: the non-git variant forbids a branch name, and the
// byspace-worktree variant requires mainRepoRoot as a string. Emitting one shape for all three
// cases makes the whole fetch_workspaces_response fail validation client-side.
func buildProjectCheckoutPayload(cwd string, isGit bool, branch *string, isBySpaceOwned bool, mainRepoRoot *string) map[string]any {
	if !isGit {
		return map[string]any{
			"cwd":                    cwd,
			"isGit":                  false,
			"currentBranch":          nil,
			"remoteUrl":              nil,
			"isBySpaceOwnedWorktree": false,
			"mainRepoRoot":           nil,
		}
	}
	if isBySpaceOwned {
		root := cwd
		if mainRepoRoot != nil && strings.TrimSpace(*mainRepoRoot) != "" {
			root = *mainRepoRoot
		}
		return map[string]any{
			"cwd":                    cwd,
			"isGit":                  true,
			"currentBranch":          branch,
			"remoteUrl":              nil,
			"isBySpaceOwnedWorktree": true,
			"mainRepoRoot":           root,
		}
	}
	return map[string]any{
		"cwd":                    cwd,
		"isGit":                  true,
		"currentBranch":          branch,
		"remoteUrl":              nil,
		"isBySpaceOwnedWorktree": false,
		"mainRepoRoot":           mainRepoRoot,
	}
}

// idempotentAgents deduplicates create_agent_request retries by idempotencyKey so a flaky
// transport cannot spawn two agents for one user action.
func (s *Server) lookupIdempotentAgent(key string) (store.AgentRecord, bool) {
	s.mu.Lock()
	agentID, ok := s.idempotentAgents[key]
	s.mu.Unlock()
	if !ok {
		return store.AgentRecord{}, false
	}
	rec, err := s.store.GetAgent(agentID)
	if err != nil || rec == nil {
		return store.AgentRecord{}, false
	}
	return *rec, true
}

func (s *Server) rememberIdempotentAgent(key, agentID string) {
	if strings.TrimSpace(key) == "" {
		return
	}
	s.mu.Lock()
	if s.idempotentAgents == nil {
		s.idempotentAgents = make(map[string]string)
	}
	s.idempotentAgents[key] = agentID
	s.mu.Unlock()
}

// applyCORS writes the allow-listed CORS headers and answers preflight requests.
// It reports whether the request was fully handled.
func (s *Server) applyCORS(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin != "" {
		for _, allowed := range s.corsOrigins() {
			if allowed == "*" || allowed == origin {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Vary", "Origin")
				break
			}
		}
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	return false
}

// corsOrigins caches the resolved allow-list; config changes are rare and the
// middleware runs on every request.
func (s *Server) corsOrigins() []string {
	s.corsMu.RLock()
	if s.corsCache != nil {
		defer s.corsMu.RUnlock()
		return s.corsCache
	}
	s.corsMu.RUnlock()

	origins := s.store.CORSAllowedOrigins()
	s.corsMu.Lock()
	s.corsCache = origins
	s.corsMu.Unlock()
	return origins
}

// projectIdentityKey is the grouping key the sidebar joins on: the derived remote/path identity,
// falling back to the project id only when a record predates key derivation.
func projectIdentityKey(prj store.ProjectRecord) string {
	if prj.ProjectKey != nil && strings.TrimSpace(*prj.ProjectKey) != "" {
		return *prj.ProjectKey
	}
	return prj.ProjectID
}

// startUsagePolling samples the provider's token/cost accounting while a turn is in flight.
//
// The composer's context ring and session cost come from `agent.lastUsage`, which only exists
// if the daemon keeps asking. Node runs PiUsagePoller on a 3s timer; doing it only at turn end
// means the ring sits at 0% for the whole run and the hover tooltip has no data to show.
func (mp *managedPi) startUsagePolling(s *Server, sess providers.ManagedSession) {
	// pi emits one turn_started per model step (a tool-using turn has several), so this must
	// be idempotent: restarting the ticker on every step means it never reaches its first tick
	// when steps are short.
	stop, started := mp.beginUsagePolling()
	if !started {
		return
	}
	go func() {
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				uctx, ucancel := context.WithTimeout(context.Background(), 5*time.Second)
				usage := sess.Usage(uctx)
				ucancel()
				if usage == nil {
					continue
				}
				s.publishAgentUsage(mp, usage)
			}
		}
	}()
}

// beginUsagePolling hands out a fresh stop channel unless a sampler is already running. The check
// and the assignment have to be one step: two turn_started events racing would otherwise both see
// no sampler, and the second would drop the first one's channel on a goroutine nobody can stop.
func (mp *managedPi) beginUsagePolling() (chan struct{}, bool) {
	mp.usageMu.Lock()
	defer mp.usageMu.Unlock()
	if mp.usageStop != nil {
		return nil, false
	}
	stop := make(chan struct{})
	mp.usageStop = stop
	return stop, true
}

// stopUsagePolling ends the in-flight usage sampler; safe to call when none is running, and from
// several goroutines at once — only the first caller closes the channel.
func (mp *managedPi) stopUsagePolling() {
	mp.usageMu.Lock()
	defer mp.usageMu.Unlock()
	if mp.usageStop != nil {
		close(mp.usageStop)
		mp.usageStop = nil
	}
}

// usagePollingActive reports whether a usage sampler is running for this turn.
func (mp *managedPi) usagePollingActive() bool {
	mp.usageMu.Lock()
	defer mp.usageMu.Unlock()
	return mp.usageStop != nil
}

// captureFinalUsage samples token/cost accounting once the provider has gone idle.
//
// pi rejects get_session_stats while it is still streaming, so this must run after agent_end
// rather than at turn end. Mirrors PiUsagePoller.completeTurn in the node daemon.
func (s *Server) captureFinalUsage(mp *managedPi, sess providers.ManagedSession) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Give the provider a moment to settle before asking; a retry covers a slow flush.
	var usage *sdk.AgentUsage
	for attempt := 0; attempt < 3; attempt++ {
		usage = sess.Usage(ctx)
		if usage != nil {
			break
		}
		select {
		case <-time.After(500 * time.Millisecond):
		case <-ctx.Done():
			return
		}
	}
	if usage == nil {
		return
	}
	s.publishAgentUsage(mp, usage)
}

func (s *Server) publishAgentUsage(mp *managedPi, usage *sdk.AgentUsage) {
	s.mu.Lock()
	if s.agents[mp.recordSnapshot().ID] != mp || mp.closing.Load() {
		s.mu.Unlock()
		return
	}
	mp.settlingTurns++
	recCopy := mp.mutateRecord(func(rec *store.AgentRecord) { rec.Usage = usage })
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		mp.settlingTurns--
		s.mu.Unlock()
	}()
	s.broadcastAgentUpdate(recCopy)
}

// syncFromMetadata renders a directory read's `sync` block for the wire.
//
// The block is always present, because the client decides from `mode` whether its replica can be
// advanced: an absent block would read as "snapshot" and is what the daemon sent before it had any
// sequencing at all.
func syncFromMetadata(meta directorysync.Metadata) map[string]any {
	removals := make([]any, 0, len(meta.Removals))
	for _, removal := range meta.Removals {
		removals = append(removals, map[string]any{"id": removal.ID, "seq": removal.Seq})
	}
	out := map[string]any{
		"generation": meta.Generation,
		"headSeq":    meta.HeadSeq,
		"mode":       meta.Mode,
		"removals":   removals,
	}
	// `reason` is optional and only meaningful on a snapshot; an empty string would be a reason
	// that does not exist.
	if meta.Reason != "" && meta.Mode == "snapshot" {
		out["reason"] = meta.Reason
	}
	return out
}

// markDirectorySyncSink records that this socket understands per-row sequences.
func (s *Server) markDirectorySyncSink(sink frameSink) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, connected := s.connections[sink]; connected {
		s.directorySyncSinks[sink] = true
	}
}

// directorySyncEnabledFor reports whether this socket asked for directory sequencing.
func (s *Server) directorySyncEnabledFor(sink frameSink) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.directorySyncSinks[sink]
}

// parseSyncCursor reads the client's cursor off a request.
//
// A nil cursor means the client asked for a plain snapshot: it never sent one, so it does not
// understand per-row sequences and the live broadcasts it receives leave `seq` off.
func parseSyncCursor(raw json.RawMessage, field string) (directorysync.Cursor, bool) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return directorysync.Cursor{}, false
	}
	payload, ok := envelope[field]
	if !ok {
		return directorysync.Cursor{}, false
	}
	var cursor struct {
		Generation string `json:"generation"`
		AfterSeq   *int64 `json:"afterSeq"`
	}
	if err := json.Unmarshal(payload, &cursor); err != nil {
		return directorysync.Cursor{}, false
	}
	return directorysync.Cursor{Generation: cursor.Generation, AfterSeq: cursor.AfterSeq}, true
}

// broadcastWorkspaceUpsert tells connected clients that one workspace changed.
//
// The app maintains a directory replica and applies these deltas; without them the sidebar
// only changes on a full fetch, so an archived or newly created workspace lingers until reload.
func (s *Server) broadcastWorkspaceUpsert(ws store.WorkspaceRecord, prj store.ProjectRecord) {
	s.broadcastWorkspaceUpsertStatus(ws, prj, "")
}

// broadcastWorkspaceUpsertStatus is broadcastWorkspaceUpsert with the status overridden.
//
// The override exists for one case: a workspace created together with its first agent. The
// stored record has no status of its own, and its first agent does not exist yet, so the honest
// descriptor is `done` — but only for the few hundred milliseconds until the agent is created,
// and the sidebar would flash the new workspace in the Done group and then move it to Running.
// Node emits the create update with `status: "running"` for the same reason.
func (s *Server) broadcastWorkspaceUpsertStatus(ws store.WorkspaceRecord, prj store.ProjectRecord, status string) {
	// A workspace created, archived or moved changes which checkouts have a PR to poll.
	defer s.notePRStatusWorkspaceTouched(ws.Cwd, ws.ArchivedAt != nil)
	if ws.ArchivedAt != nil {
		s.broadcastWorkspaceRemoval(ws.WorkspaceID, prj.ProjectID)
		return
	}
	if status == bucketRunning {
		s.markPendingInitialAgent(ws.WorkspaceID)
	}
	descriptor := s.workspaceDescriptor(ws, prj)
	if status != "" {
		descriptor["status"] = status
	}
	s.broadcastDirectoryUpdate("workspace_update", func(includeSequence bool) map[string]any {
		return s.directory.SequenceWorkspaceUpdate(
			map[string]any{"kind": "upsert", "workspace": descriptor},
			descriptor,
			ws.WorkspaceID,
			includeSequence,
		)
	})
}

// broadcastWorkspaceRemoval publishes a workspace deletion and its tombstone.
func (s *Server) broadcastWorkspaceRemoval(workspaceID, projectID string) {
	s.clearPendingInitialAgent(workspaceID)
	payload := s.archiveRemovePayload(workspaceID, projectID)
	s.broadcastDirectoryUpdate("workspace_update", func(includeSequence bool) map[string]any {
		return s.directory.SequenceWorkspaceUpdate(payload, nil, workspaceID, includeSequence)
	})
}

// broadcastProjectUpsert publishes a project and advances its sequence.
func (s *Server) broadcastProjectUpsert(descriptor map[string]any) {
	s.broadcastDirectoryUpdate("project.update", func(includeSequence bool) map[string]any {
		projectID, _ := descriptor["projectId"].(string)
		return s.directory.SequenceProjectUpdate(
			map[string]any{"kind": "upsert", "project": descriptor},
			descriptor,
			projectID,
			includeSequence,
		)
	})
}

// broadcastProjectRemoval publishes a project deletion and its tombstone.
func (s *Server) broadcastProjectRemoval(projectID string) {
	s.broadcastDirectoryUpdate("project.update", func(includeSequence bool) map[string]any {
		return s.directory.SequenceProjectUpdate(
			map[string]any{"kind": "remove", "projectId": projectID},
			nil,
			projectID,
			includeSequence,
		)
	})
}

// broadcastDirectoryUpdate renders one directory update for each audience.
//
// The sequencing fields are per socket, not per message: the sequence is assigned once, but a socket
// that never sent a cursor does not read `seq`, and sending it there would make two clients disagree
// about the same row. The payload is therefore rebuilt for each audience — at most two, so the cost
// is one extra map.
func (s *Server) broadcastDirectoryUpdate(msgType string, build func(includeSequence bool) map[string]any) {
	var sequenced, plain []frameSink
	s.mu.Lock()
	for sink, handshaked := range s.connections {
		if !handshaked {
			continue
		}
		if s.directorySyncSinks[sink] {
			sequenced = append(sequenced, sink)
			continue
		}
		plain = append(plain, sink)
	}
	for sink := range s.mcpCaptureSinks {
		if _, connected := s.connections[sink]; !connected {
			plain = append(plain, sink)
		}
	}
	s.mu.Unlock()

	ctx := context.Background()
	if len(sequenced) > 0 {
		payload := build(true)
		for _, sink := range sequenced {
			_ = s.sendSessionMsg(ctx, sink, msgType, payload)
		}
	}
	if len(plain) > 0 {
		payload := build(false)
		for _, sink := range plain {
			_ = s.sendSessionMsg(ctx, sink, msgType, payload)
		}
	}
}

// createdWorkspaceStatusOverride returns the status a synchronously created workspace announces.
//
// A create request carrying a first agent is a single user action that produces two records, and
// only the workspace exists when the update goes out. Announcing `done` there is what made the
// sidebar group a brand-new, still-initialising workspace under Done. Empty means "use the stored
// status".
func createdWorkspaceStatusOverride(firstAgentContext any) string {
	if firstAgentContext == nil {
		return ""
	}
	return "running"
}

// broadcastCheckoutStatusUpdate pushes a fresh git status for one checkout.
//
// The app subscribes to this and patches its query cache; polling `checkout_status_request`
// instead would mean every open workspace re-reads git on a timer.
func (s *Server) broadcastCheckoutStatusUpdate(ctx context.Context, cwd string) {
	if strings.TrimSpace(cwd) == "" {
		return
	}
	// Serving a checkout is the moment to start watching it: the caller here is a workspace being
	// created or opened, and the user's first edit is what the sidebar is waiting for.
	s.noteCheckoutSetChanged()
	st := workspace.GetCheckoutStatus(ctx, cwd, "")
	s.storeCheckoutGitRuntimeFromStatus(cwd, st)
	s.broadcastSessionMsg("checkout_status_update", st)
}

// providerSnapshotHash fingerprints a provider catalog so the client can tell an unchanged
// snapshot from a rebuilt one, and so `ifNoneMatch` has something stable to compare against.
func providerSnapshotHash(entries []map[string]any) string {
	b, err := json.Marshal(entries)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return "psh_" + hex.EncodeToString(sum[:8])
}

// providerFetchedAt builds the per-provider timestamp map the providers sheet renders as
// "last refreshed", taking each entry's own fetchedAt.
func providerFetchedAt(entries []map[string]any, fallback string) map[string]string {
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		provider, _ := entry["provider"].(string)
		if provider == "" {
			continue
		}
		if ts, ok := entry["fetchedAt"].(string); ok && ts != "" {
			out[provider] = ts
			continue
		}
		if entry["error"] != nil {
			continue
		}
		out[provider] = fallback
	}
	return out
}

// projectForWorkspace returns the project record that owns a workspace.
func (s *Server) projectForWorkspace(projectID string) (store.ProjectRecord, bool) {
	projects, _ := s.store.ListProjects()
	for _, prj := range projects {
		if prj.ProjectID == projectID {
			return prj, true
		}
	}
	return store.ProjectRecord{}, false
}

// hostAllowed decides whether a request's Host header may be served.
//
// Ported from the hostnames allow-list in config.ts. A daemon bound to loopback is still
// reachable by name from a browser: DNS rebinding points evil.example at 127.0.0.1 and the
// request arrives with Host: evil.example. Loopback literals and the operator's configured
// hostnames are the only Hosts that should be accepted.
func (s *Server) hostAllowed(hostHeader string) bool {
	host := hostHeader
	if h, _, err := net.SplitHostPort(hostHeader); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return true
	}

	// IP literals are unambiguous: the browser cannot rebind an IP.
	if ip := net.ParseIP(host); ip != nil {
		return true
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}

	s.mu.Lock()
	allowed := append([]string(nil), s.allowedHostnames...)
	s.mu.Unlock()
	for _, entry := range allowed {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry == "" {
			continue
		}
		// "*" keeps the daemon usable behind an arbitrary reverse proxy; it is the
		// operator's explicit choice, not a default.
		if entry == "*" || entry == host {
			return true
		}
		// Support a leading-dot suffix rule (".example.com").
		if strings.HasPrefix(entry, ".") && strings.HasSuffix(host, entry) {
			return true
		}
	}

	// No allow-list configured means "not restricted", which is the node default: the check
	// exists for operators who opt in, not as a policy imposed on every install.
	if len(allowed) == 0 {
		return true
	}
	return false
}

// resolveAllowedHostnames merges the persisted hostnames config with the environment.
//
// The env var wins when set, matching the precedence the node daemon documents: an operator
// launching the container with BYSPACE_HOSTNAMES expects it to apply, not to be overridden by
// whatever an old config.json happens to hold.
func resolveAllowedHostnames(st *store.Store) []string {
	split := func(raw string) []string {
		out := make([]string, 0, 4)
		for _, part := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	}

	for _, key := range []string{"BYSPACE_HOSTNAMES", "BYSPACE_ALLOWED_HOSTS"} {
		if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
			return split(raw)
		}
	}
	if cfg := st.LoadDaemonConfig(); cfg != nil {
		if list, ok := cfg["hostnames"].([]any); ok {
			out := make([]string, 0, len(list))
			for _, item := range list {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, strings.TrimSpace(s))
				}
			}
			return out
		}
	}
	return nil
}

// agentLoad is one in-flight cold start, shared by every concurrent caller.
type agentLoad struct {
	done chan struct{}
	err  error
}

// lastActivityOf reports when an agent last did work.
//
// Falls back to updatedAt for records written before LastActivityAt was maintained: a nil would
// make the sidebar's activity ordering lose the agent entirely, and the protocol requires a
// string.
func lastActivityOf(rec store.AgentRecord) string {
	if rec.LastActivityAt != "" {
		return rec.LastActivityAt
	}
	return rec.UpdatedAt
}

// ControlRequest is a client's restart or stop ask, handed to the process that owns the daemon.
//
// A server cannot restart itself — it does not own its process. The command or app that started it
// does, so the ask travels out rather than being acted on here.
type ControlRequest struct {
	Restart bool
	Reason  string
}

// ControlRequests reports the channel a client's restart/stop ask arrives on. Asks arrive oldest
// first, and none is dropped because the owner has not read the one before it yet.
func (s *Server) ControlRequests() <-chan ControlRequest { return s.controlRequests }

// requestControl asks the process owner to restart or stop.
//
// Every ask is kept, oldest first, and handed over in order: a restart pressed while another ask
// was still waiting for the owner used to be dropped, so that client was told nothing and the
// daemon kept running. Queueing rather than sending here keeps the client from waiting on the
// owner.
func (s *Server) requestControl(req ControlRequest) {
	s.requestControlAfterAck(req, nil)
}

type queuedControlRequest struct {
	request ControlRequest
	ready   <-chan struct{}
}

// Reserve the FIFO position before sending the acknowledgement. The drainer waits for that
// individual write, even when it was already delivering an earlier request.
func (s *Server) requestControlAfterAck(req ControlRequest, acknowledge func()) {
	ready := make(chan struct{})
	defer close(ready)
	s.controlMu.Lock()
	s.controlQueue = append(s.controlQueue, queuedControlRequest{request: req, ready: ready})
	start := !s.controlDraining
	s.controlDraining = true
	s.controlMu.Unlock()
	if start {
		go s.deliverControlRequests()
	}
	if acknowledge != nil {
		acknowledge()
	}
}

// deliverControlRequests hands the queued asks to the process owner, one at a time, until none
// is left. It waits for the owner, never for the client that asked.
func (s *Server) deliverControlRequests() {
	for {
		s.controlMu.Lock()
		if len(s.controlQueue) == 0 {
			s.controlDraining = false
			s.controlMu.Unlock()
			return
		}
		req := s.controlQueue[0]
		s.controlQueue = s.controlQueue[1:]
		s.controlMu.Unlock()
		select {
		case <-req.ready:
		case <-s.pollStop:
			return
		}
		select {
		case s.controlRequests <- req.request:
		case <-s.pollStop:
			return
		}
	}
}

// RequestRestart asks the process owner to restart the daemon for the given reason.
func (s *Server) RequestRestart(reason string) {
	s.requestControl(ControlRequest{
		Restart: true,
		Reason:  reason,
	})
}

// filterSnapshotEntries keeps only the providers named in a refresh request.
//
// Narrowing rather than replacing: the response and the broadcast carry the same set, so a client
// that asked for one provider does not see the others vanish from its catalog.
func filterSnapshotEntries(entries []map[string]any, wanted []string) []map[string]any {
	keep := make(map[string]bool, len(wanted))
	for _, id := range wanted {
		keep[strings.ToLower(strings.TrimSpace(id))] = true
	}
	out := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		id, _ := entry["provider"].(string)
		if keep[strings.ToLower(id)] {
			out = append(out, entry)
		}
	}
	return out
}

// effectiveThinkingOptionID reports the thinking level the agent is actually running at.
//
// Ported from resolveEffectiveThinkingOptionId. The distinction matters when a provider silently
// clamps the request: `max` on a model that tops out at `high` runs at `high`, and the UI should say
// so rather than showing a level that is not in effect. Runtime wins when it has said anything;
// otherwise the configured value is the best available answer.
func effectiveThinkingOptionID(rec store.AgentRecord, configured any) any {
	if rec.RuntimeInfo != nil {
		// Node's test is property presence (`"thinkingOptionId" in runtimeInfo`), which also
		// distinguishes an explicit null. A *string cannot: JSON null and a missing key both
		// unmarshal to nil. So an explicit null here falls back to the configured value rather than
		// reporting null. The providers that write this field write it only when they know the
		// level, so the divergent case does not arise in practice; it is noted rather than papered
		// over with a custom unmarshaler for a case nothing produces.
		if rec.RuntimeInfo.ThinkingOptionID != nil {
			normalized := strings.TrimSpace(*rec.RuntimeInfo.ThinkingOptionID)
			if normalized == "" {
				return nil
			}
			return normalized
		}
	}
	return configured
}

// ensureUnarchivedAgentLoaded loads an agent and confirms it was not archived meanwhile.
//
// Ported from ensureUnarchivedAgentLoaded. The check runs twice on purpose: an archive can land
// between the first read and the load finishing, and the loaded agent would then be a running process
// for a conversation the user just removed — spending tokens on work nobody will read. The second
// check closes it again before returning the error.
//
// Callers that start a turn use this; callers that only read a record do not need it.
func (s *Server) ensureUnarchivedAgentLoaded(agentID string) (*managedPi, error) {
	if record, err := s.store.GetAgent(agentID); err == nil && record != nil && record.ArchivedAt != nil {
		return nil, fmt.Errorf("agent is archived: %s", agentID)
	}

	mp, err := s.ensureAgentLoaded(agentID)
	if err != nil {
		return nil, err
	}

	// The second read is the point: it catches an archive that landed during the load.
	if record, readErr := s.store.GetAgent(agentID); readErr == nil && record != nil && record.ArchivedAt != nil {
		// Closing the runtime we just loaded is a lifecycle mutation: wait for a collection that is
		// already closing it, and close only the runtime that is still registered.
		defer s.beginLifecycleMutation(agentID)()
		s.mu.Lock()
		stillRegistered := s.agents[agentID] == mp
		if stillRegistered {
			delete(s.agents, agentID)
		}
		s.mu.Unlock()
		if stillRegistered {
			_ = mp.closeSession()
		}
		s.revokeAgentMCPTokenQuietly(agentID)
		return nil, fmt.Errorf("agent is archived: %s", agentID)
	}
	return mp, nil
}

// AgentRunStartTimeout bounds how long a prompt may be accepted without the provider starting a turn.
//
// Ported from AGENT_RUN_START_TIMEOUT_MS. A provider that swallows the prompt and never emits
// turn_started leaves the client spinning with no way to tell "working" from "hung". The prompt itself
// returns eventually, but the timeout is what turns the wait into an error the user can act on.
const AgentRunStartTimeout = 60 * time.Second

// waitForRunStart waits until the agent's status becomes running, or the timeout expires.
//
// Returns nil when the turn started (or already finished — a fast turn can complete inside the wait),
// and an error naming the phase when it did not. Ported from waitForAgentRunStartWithTimeout: the
// message includes "(phase: run start)" so a log reader can tell this apart from a turn that hung
// mid-stream.
func (s *Server) waitForRunStart(ctx context.Context, agentID, provider string) error {
	deadline := time.Now().Add(AgentRunStartTimeout)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}

		// Read the runtime when it exists and the stored record otherwise: a prompt can be accepted
		// for an agent that has not been loaded yet, and the record is where the daemon writes the
		// status either way.
		s.mu.Lock()
		mp := s.agents[agentID]
		status := ""
		if mp != nil {
			status = mp.recordSnapshot().LastStatus
		}
		s.mu.Unlock()
		if status == "" {
			if record, err := s.store.GetAgent(agentID); err == nil && record != nil {
				status = record.LastStatus
			}
		}

		// Running means the turn started. Idle means it already finished — a short turn can complete
		// before the first tick, and treating that as a timeout would report failure for a successful
		// run.
		if status == "running" || status == "idle" {
			return nil
		}
		// closed and error are terminal too: the turn is over, one way or another.
		if status == "closed" || status == "error" {
			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("%s run did not start within %d seconds (phase: run start)", provider, int(AgentRunStartTimeout.Seconds()))
		}
	}
}

// derefOr reads an optional string with a fallback.
func derefOr(value *string, fallback string) string {
	if value == nil {
		return fallback
	}
	return *value
}

// providerOptionsOf reads an agent's provider options, nil when it has none.
//
// Nil rather than an empty map: `providerOptions` is optional in the snapshot schema, and an empty
// object tells the provider sheet "configured, all defaults" instead of "not configured".
func providerOptionsOf(rec store.AgentRecord) map[string]any {
	if rec.Config == nil || len(rec.Config.ProviderOptions) == 0 {
		return nil
	}
	return rec.Config.ProviderOptions
}

// featureValuesOf reads the provider feature toggles a client set at create time.
func mcpServersOf(rec store.AgentRecord) map[string]sdk.MCPServerConfig {
	if rec.Config == nil || len(rec.Config.MCPServers) == 0 {
		return nil
	}
	return stripInternalAgentMCPServer(rec.Config.MCPServers)
}

// snapshotFeaturesForRecord overlays the agent's saved feature values onto the provider's
// feature definitions so snapshots report what the agent actually runs with.
func snapshotFeaturesForRecord(rec store.AgentRecord) []providers.FeatureDefinition {
	features := providers.GetProviderSpec(rec.Provider).Features
	if rec.Config == nil || len(rec.Config.FeatureValues) == 0 || len(features) == 0 {
		return features
	}
	overridden := make([]providers.FeatureDefinition, len(features))
	copy(overridden, features)
	for index := range overridden {
		if value, ok := rec.Config.FeatureValues[overridden[index].ID]; ok {
			overridden[index].DefaultValue = value
		}
	}
	return overridden
}

func featureValuesOf(rec store.AgentRecord) map[string]any {
	if rec.Config == nil || len(rec.Config.FeatureValues) == 0 {
		return nil
	}
	return rec.Config.FeatureValues
}

// renderAttachment turns one composer attachment into the text the model reads.
//
// The switch mirrors renderPromptAttachmentAsText.
func renderAttachment(att promptAttachment, fallbackName string) string {
	switch att.Type {
	case "forge_change_request":
		return attachment.ChangeRequest(att.Forge, att.Number, att.Title, att.URL, att.Body,
			att.ProjectPath, att.BaseRefName, att.HeadRefName)
	case "forge_issue":
		return attachment.Issue(att.Forge, att.Number, att.Title, att.URL, att.Body, att.ProjectPath)
	case "review":
		comments := make([]attachment.ReviewComment, 0, len(att.Comments))
		for _, comment := range att.Comments {
			lines := make([]attachment.ReviewLine, 0, len(comment.Context.Lines))
			for _, line := range comment.Context.Lines {
				lines = append(lines, attachment.ReviewLine{
					OldLineNumber: line.OldLineNumber,
					NewLineNumber: line.NewLineNumber,
					Type:          line.Type,
					Content:       line.Content,
				})
			}
			comments = append(comments, attachment.ReviewComment{
				FilePath:   comment.FilePath,
				Side:       comment.Side,
				LineNumber: comment.LineNumber,
				Body:       comment.Body,
				HunkHeader: comment.Context.HunkHeader,
				Target: attachment.ReviewLine{
					OldLineNumber: comment.Context.TargetLine.OldLineNumber,
					NewLineNumber: comment.Context.TargetLine.NewLineNumber,
					Type:          comment.Context.TargetLine.Type,
					Content:       comment.Context.TargetLine.Content,
				},
				Lines: lines,
			})
		}
		return attachment.Review(att.ReviewMode, att.Cwd, att.BaseRef, comments)
	case "text":
		return attachment.Text(att.Text, att.Path, fallbackName, att.MimeType)
	case "uploaded_file":
		if strings.TrimSpace(att.Path) != "" {
			// A materialised file is more useful with its path than with a size: the model can read
			// it, and the size is what it learns from reading.
			return attachment.UploadedFile(fallbackName, att.Path, att.MimeType, att.Size)
		}
		return attachment.UploadedFile(fallbackName, "", att.MimeType, att.Size)
	}

	// Fallback for a kind this build does not render: name it and its path so the model at least
	// knows something was attached.
	if strings.TrimSpace(att.Path) != "" {
		return fmt.Sprintf("[Attached file: %s (%s) at %s]", fallbackName, att.MimeType, att.Path)
	}
	return ""
}

// resolveChildCwd resolves a requested directory against the parent's.
//
// Ported from resolveChildAgentCwd: an empty request means "wherever the parent is", and a relative
// one is relative to the parent. A path that is already absolute is left alone — a caller that names
// /tmp/x means /tmp/x, not /parent/tmp/x. filepath.Join would otherwise clean away a leading slash.
func resolveChildCwd(parentCwd, requested string) string {
	trimmed := strings.TrimSpace(requested)
	if trimmed == "" {
		return parentCwd
	}
	expanded := trimmed
	if strings.HasPrefix(expanded, "~") {
		if userHome, err := os.UserHomeDir(); err == nil {
			expanded = filepath.Join(userHome, strings.TrimPrefix(expanded, "~"))
		}
	}
	if filepath.IsAbs(expanded) {
		return filepath.Clean(expanded)
	}
	return filepath.Join(parentCwd, expanded)
}

// draftModelFromConfig reads the model id out of a provider draft config.
//
// The draft is the shape the provider sheet posts; a missing or non-string model yields "", which
// ProviderFeaturesFor treats as "no model chosen" and so hides model-gated features.
func draftModelFromConfig(draft map[string]any) string {
	if draft == nil {
		return ""
	}
	if model, ok := draft["model"].(string); ok {
		return strings.TrimSpace(model)
	}
	if model, ok := draft["modelId"].(string); ok {
		return strings.TrimSpace(model)
	}
	return ""
}

// firstNonEmptyTrimmed returns the first value with content.
//
// Used where a request accepts the same fact under more than one key: guessing which one a client sends is how a field
// ends up silently read from the wrong place.
func firstNonEmptyTrimmed(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// mergeProviderConfig layers a draft over the saved provider entry. The draft carries the live
// selection (provider, cwd, mode, model) and sometimes an unsaved `extends`; the saved entry carries
// everything the draft omits, and the draft wins wherever both are present.
func mergeProviderConfig(saved, draft map[string]any) map[string]any {
	if len(saved) == 0 && len(draft) == 0 {
		return nil
	}
	merged := make(map[string]any, len(saved)+len(draft))
	for key, value := range saved {
		merged[key] = value
	}
	for key, value := range draft {
		merged[key] = value
	}
	return merged
}

// requestCwd reads a request's cwd.
func requestCwd(raw json.RawMessage) string {
	var req struct {
		Cwd string `json:"cwd"`
	}
	_ = json.Unmarshal(raw, &req)
	return req.Cwd
}

// restartAgentSession relaunches an agent's provider process with the settings now in its record.
//
// Some providers read model, mode, thinking level or feature toggles once, when the process starts.
// Recording the change and telling the user to restart was a two-step procedure they could not
// perform from the app; this does the restart instead, resuming the provider's own session and
// seeding the daemon-side timeline so the conversation survives. A running turn is refused: the
// user has to stop it first, because the relaunch kills it.
func (s *Server) restartAgentSession(ctx context.Context, mp *managedPi) (*managedPi, error) {
	if mp == nil || mp.session == nil {
		return nil, errors.New("no session to restart")
	}
	// A restart replaces the runtime, so it waits for a collection that is already closing this one
	// and vetoes a sweep that starts while it runs.
	rec := mp.recordSnapshot()
	defer s.beginLifecycleMutation(rec.ID)()
	s.mu.Lock()
	registered := s.agents[rec.ID] == mp
	s.mu.Unlock()
	if registered {
		state, err := mp.session.GetState(ctx)
		if err == nil && state != nil && state.IsStreaming {
			return nil, errors.New("stop the running turn before changing this setting")
		}
	}
	previous := mp.session.Timeline()
	if registered {
		s.mu.Lock()
		if s.agents[rec.ID] == mp {
			delete(s.agents, rec.ID)
		}
		s.mu.Unlock()
		_ = mp.closeSession()
		s.revokeAgentMCPTokenQuietly(rec.ID)
	} else {
		// The runtime was collected while this call waited, or an archive took it out of the map.
		// Closing it again would close a session the sweep already closed, and relaunching an
		// archived or deleted conversation would bring back something the user removed.
		if stored, err := s.store.GetAgent(rec.ID); err != nil || stored == nil {
			return nil, fmt.Errorf("agent no longer exists: %s", rec.ID)
		} else if stored.ArchivedAt != nil {
			return nil, fmt.Errorf("agent is archived: %s", rec.ID)
		}
	}

	restarted, err := s.startOrGetPiAgent(rec)
	if err != nil {
		return nil, err
	}
	// Seed after start: the new session owns the timeline from here on, and the rows the user
	// already sees must survive the relaunch.
	restarted.seedHistory(previous)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	restartBase := restarted.recordSnapshot()
	_, updated, persistErr := s.store.UpdateAgent(restartBase.ID, func(rec *store.AgentRecord) bool {
		if rec.Provider != restartBase.Provider || rec.ArchivedAt != nil {
			return false
		}
		rec.UpdatedAt = now
		return true
	})
	if persistErr != nil {
		slog.Warn("could not save restarted agent state", "agentId", restartBase.ID, "error", persistErr)
	} else if updated {
		s.mu.Lock()
		recCopy := restarted.mutateRecord(func(rec *store.AgentRecord) {
			rec.UpdatedAt = now
		})
		s.mu.Unlock()
		s.broadcastAgentUpdate(recCopy)
	}
	return restarted, nil
}

// discardCreatedAgent undoes an agent that was created and then refused.
//
// The record and the provider process are already live at that point, so a create that fails after
// starting one has to take both back: otherwise the caller gets an error and `byspace ls` shows an
// idle agent nothing will ever close.
func (s *Server) discardCreatedAgent(mp *managedPi, agentID string) {
	defer s.beginLifecycleMutation(agentID)()
	s.mu.Lock()
	registered := s.agents[agentID] == mp
	if registered {
		delete(s.agents, agentID)
	}
	s.mu.Unlock()
	if registered {
		_ = mp.closeSession()
	}
	s.revokeAgentMCPTokenQuietly(agentID)
	if err := s.store.DeleteAgent(agentID); err != nil {
		slog.Warn("could not delete discarded agent record", "agentId", agentID, "error", err)
	}
	s.broadcastAgentRemoval(agentID)
}
