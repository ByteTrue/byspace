package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/skip2/go-qrcode"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/gitdiff"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/ByteTrue/byspace/internal/workspace"
)

type fileSubscription struct {
	id          string
	sink        frameSink
	cwd         string
	path        string
	lastVersion string
	// stamp is the file's mtime+size at the last poll. Reading a file to compute its revision
	// once a second is affordable for a source file and ruinous for a 10 MB log; the stamp is a
	// stat, and only a change in it is worth a read.
	stamp string
}

type diffSubscription struct {
	id      string
	sink    frameSink
	cwd     string
	compare map[string]any
	// sub is the engine subscription behind this pane. The engine, not this poller, decides when
	// a comparison changed: it reads only the files whose identity moved.
	sub *gitdiff.Subscription
	// generation rejects callbacks from a subscription replaced under the same client ID.
	generation uint64
	// delivered is the last revision this pane received. A body is sent only when the file changed
	// since that revision; the client keeps the rest.
	delivered uint64
}

// diffKey maps a client comparison onto the engine key. Two panes on the same checkout and the
// same comparison share one computation.
func diffKey(cwd string, compare map[string]any) gitdiff.Key {
	mode, _ := compare["mode"].(string)
	baseRef, _ := compare["baseRef"].(string)
	ignoreWhitespace, _ := compare["ignoreWhitespace"].(bool)
	return gitdiff.Key{
		Cwd:              workspace.CanonicalCwd(cwd),
		Base:             baseRef,
		Committed:        strings.TrimSpace(mode) == "base",
		IgnoreWhitespace: ignoreWhitespace,
	}
}

func isLoopbackAddr(remoteAddr string) bool {
	if remoteAddr == "" {
		return true
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) handleHTTPTerminalActivity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isLoopbackAddr(r.RemoteAddr) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"Forbidden"}`))
		return
	}

	var body struct {
		TerminalID string `json:"terminalId"`
		Token      string `json:"token"`
		State      string `json:"state"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.TerminalID == "" || body.Token == "" || body.State == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"Invalid terminal activity report"}`))
		return
	}

	s.mu.Lock()
	slot, ok := s.terminalSlotsByID[body.TerminalID]
	var sess = s.terminals[slot]
	s.mu.Unlock()

	if !ok || sess == nil || !sess.ValidateActivityToken(body.Token) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"Forbidden"}`))
		return
	}

	normState := "idle"
	switch body.State {
	case "running", "working":
		normState = "working"
	case "attention", "needs-input":
		normState = "attention"
	}
	if sess.SetActivity(normState) {
		s.broadcastTerminalsChanged(sess.Cwd, sess.WorkspaceID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) broadcastTerminalsChanged(cwd, workspaceID string) {
	nowMs := time.Now().UnixMilli()
	type terminalDirectoryTarget struct {
		sink   frameSink
		scopes []terminalDirectorySubscription
	}
	s.mu.Lock()
	terminals := make([]*terminal.Session, 0, len(s.terminals))
	for _, t := range s.terminals {
		if t != nil {
			terminals = append(terminals, t)
		}
	}
	targets := make([]terminalDirectoryTarget, 0)
	for sink, handshaked := range s.connections {
		if !handshaked {
			continue
		}
		scopes := s.terminalDirectorySubscribers[sink]
		if len(scopes) == 0 {
			continue
		}
		matching := make([]terminalDirectorySubscription, 0, len(scopes))
		for _, scope := range scopes {
			if terminalDirectoryScopeMatchesEvent(scope, cwd, workspaceID) {
				matching = append(matching, scope)
			}
		}
		if len(matching) > 0 {
			targets = append(targets, terminalDirectoryTarget{sink: sink, scopes: matching})
		}
	}
	s.mu.Unlock()

	if len(targets) > 0 {
		type terminalEntry struct {
			session *terminal.Session
			payload map[string]any
		}
		entries := make([]terminalEntry, 0, len(terminals))
		for _, t := range terminals {
			if workspaceID != "" && t.WorkspaceID != "" && t.WorkspaceID != workspaceID {
				continue
			}
			entries = append(entries, terminalEntry{session: t, payload: terminalInfoPayload(t, nowMs)})
		}
		for _, target := range targets {
			list := make([]map[string]any, 0, len(entries))
			for _, entry := range entries {
				if terminalMatchesAnyDirectoryScope(entry.session, target.scopes) {
					list = append(list, entry.payload)
				}
			}
			payload := map[string]any{"terminals": list}
			if cwd != "" {
				payload["cwd"] = cwd
			}
			_ = s.sendSessionMsg(context.Background(), target.sink, "terminals_changed", payload)
		}
	}
	// Written on every membership change: the tabs that existed when the process died are what
	// the user expects to find when the daemon comes back.
	s.persistTerminalSessions()
}

// fileStamp returns the poll key for a path, or "" when the path is not a file.
//
// The subscription starts from this value rather than from empty: the poll reports a deletion only
// when the previous stamp was non-empty, so an empty start made the first disappearance look like
// "already reported" and closed panes never learned the file had gone.
func fileStamp(cwd, relPath string) string {
	info, err := os.Stat(filepath.Join(cwd, relPath))
	if err != nil || info.IsDir() {
		return ""
	}
	return fmt.Sprintf("%d:%d", info.ModTime().UnixNano(), info.Size())
}

// RegisterFileSubscription registers a live file watcher subscription for fs.file.update notifications.
func (s *Server) RegisterFileSubscription(subID string, sink frameSink, cwd, relPath, initialVersion string) {
	if subID == "" {
		return
	}
	stamp := fileStamp(cwd, relPath)
	s.mu.Lock()
	if _, connected := s.connections[sink]; connected {
		if s.fileSubs == nil {
			s.fileSubs = make(map[string]fileSubscription)
		}
		s.fileSubs[subID] = fileSubscription{
			id:          subID,
			sink:        sink,
			cwd:         cwd,
			path:        relPath,
			lastVersion: initialVersion,
			stamp:       stamp,
		}
	}
	s.mu.Unlock()
}

// UnregisterFileSubscription removes a file watcher subscription.
func (s *Server) UnregisterFileSubscription(subID string) {
	s.mu.Lock()
	delete(s.fileSubs, subID)
	s.mu.Unlock()
}

// RegisterDiffSubscription registers a live git comparison subscription for checkout_diff_update
// notifications. The pane's first answer travels in the subscription response; the engine delivers
// every later revision of that comparison. Callers with a connection/RPC context use
// registerDiffSubscription so cancellation aborts the synchronous replay.
func (t *checkoutTracker) RegisterDiffSubscription(subID string, sink frameSink, cwd string, compare map[string]any) {
	t.registerDiffSubscription(context.Background(), subID, sink, cwd, compare)
}

func (t *checkoutTracker) registerDiffSubscription(ctx context.Context, subID string, sink frameSink, cwd string, compare map[string]any) {
	if t == nil || subID == "" || t.isClosed() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}
	s := t.srv
	key := diffKey(cwd, compare)
	// The entry is installed before subscribing: a shared comparison replays its committed result
	// from inside Subscribe, and the callback needs the entry to enqueue its delivery.
	s.mu.Lock()
	if _, connected := s.connections[sink]; !connected {
		s.mu.Unlock()
		return
	}
	previous := t.diffSubs[subID]
	t.diffGeneration++
	generation := t.diffGeneration
	t.diffSubs[subID] = diffSubscription{id: subID, sink: sink, cwd: cwd, compare: compare, generation: generation}
	t.diffSent[subID] = map[string]uint64{}
	s.mu.Unlock()
	if previous.generation != 0 {
		closeDiffWaiters(t.dropPendingDiffJob(previous.sink, subID, previous.generation))
	}

	// A shared comparison replays its committed result synchronously inside Subscribe. Wait for
	// that replay before returning so Subscription registration is a complete transition; timer
	// callbacks after Subscribe return enqueue asynchronously and never block the engine.
	var replayMu sync.Mutex
	subscribing := true
	var replayDone []chan struct{}
	sub := t.diffEngine.Subscribe(key, func(res gitdiff.Result) {
		job := diffDeliveryJob{
			subID:      subID,
			sink:       sink,
			cwd:        cwd,
			compare:    compare,
			key:        key,
			generation: generation,
			res:        res,
			regCtx:     ctx,
		}
		replayMu.Lock()
		if subscribing {
			done := make(chan struct{})
			job.waiters = append(job.waiters, done)
			replayDone = append(replayDone, done)
		}
		replayMu.Unlock()
		if !t.enqueueDiffDelivery(job) {
			closeDiffWaiters(job.waiters)
		}
	})
	replayMu.Lock()
	subscribing = false
	pendingReplay := replayDone
	replayMu.Unlock()

	canceled := false
	for _, done := range pendingReplay {
		select {
		case <-done:
		case <-ctx.Done():
			canceled = true
		case <-t.ctx.Done():
			canceled = true
		}
		if canceled {
			break
		}
	}
	if canceled || ctx.Err() != nil {
		t.discardDiffSubscription(subID, sink, generation)
		sub.Unsubscribe()
		if previous.sub != nil {
			previous.sub.Unsubscribe()
		}
		return
	}

	s.mu.Lock()
	installed := false
	if ctx.Err() == nil {
		if cur, ok := t.diffSubs[subID]; ok && cur.sink == sink && cur.generation == generation {
			cur.sub = sub
			t.diffSubs[subID] = cur
			installed = true
		}
	}
	s.mu.Unlock()
	if !installed || t.isClosed() || ctx.Err() != nil {
		// Unregistered, canceled or closed while the subscription was being created.
		if installed {
			t.discardDiffSubscription(subID, sink, generation)
		}
		sub.Unsubscribe()
	}
	if previous.sub != nil {
		previous.sub.Unsubscribe()
	}
}

func (t *checkoutTracker) discardDiffSubscription(subID string, sink frameSink, generation uint64) {
	if t == nil {
		return
	}
	s := t.srv
	s.mu.Lock()
	if cur, ok := t.diffSubs[subID]; ok && cur.sink == sink && cur.generation == generation {
		delete(t.diffSubs, subID)
		delete(t.diffSent, subID)
	}
	s.mu.Unlock()
	closeDiffWaiters(t.dropPendingDiffJob(sink, subID, generation))
}

// UnregisterDiffSubscription removes a git diff subscription.
func (t *checkoutTracker) UnregisterDiffSubscription(subID string) {
	t.unregisterDiffSubscription(subID, nil)
}

// UnregisterDiffSubscriptionForSink removes a subscription only when it still belongs to this
// sink. A delayed unsubscribe queued by an old connection must not drop a replacement connection
// that reused the subscription id.
func (t *checkoutTracker) UnregisterDiffSubscriptionForSink(sink frameSink, subID string) {
	if sink == nil {
		return
	}
	t.unregisterDiffSubscription(subID, func(ds diffSubscription) bool { return ds.sink == sink })
}

func (t *checkoutTracker) unregisterDiffSubscription(subID string, match func(diffSubscription) bool) {
	if t == nil || subID == "" {
		return
	}
	s := t.srv
	s.mu.Lock()
	ds, ok := t.diffSubs[subID]
	if ok && match != nil && !match(ds) {
		s.mu.Unlock()
		return
	}
	delete(t.diffSubs, subID)
	delete(t.diffSent, subID)
	s.mu.Unlock()
	if ok {
		// Released outside the lock: dropping the queued revision does not cancel the shared
		// connection context, and releasing the last subscriber closes the comparison.
		closeDiffWaiters(t.dropPendingDiffJob(ds.sink, subID, ds.generation))
		if ds.sub != nil {
			ds.sub.Unsubscribe()
		}
	}
}

// releaseSinkSubscriptions drops every diff pane owned by one disconnected sink. Senders for that
// exact sink are canceled so no further frame reaches the dead socket; a replacement sender on
// another sink is untouched. The sender task remains tracked for the lifecycle Close barrier.
func (t *checkoutTracker) releaseSinkSubscriptions(sink frameSink) []func() {
	if t == nil || sink == nil {
		return nil
	}
	s := t.srv
	var callbacks []func()
	var senders []*diffSender
	var waiters []chan struct{}
	s.mu.Lock()
	t.mu.Lock()
	for id, sub := range t.diffSubs {
		if sub.sink != sink {
			continue
		}
		delete(t.diffSubs, id)
		delete(t.diffSent, id)
		if sub.sub != nil {
			callbacks = append(callbacks, sub.sub.Unsubscribe)
		}
	}
	for key, sender := range t.senders {
		if key.sink != sink {
			continue
		}
		delete(t.senders, key)
		waiters = append(waiters, takeDiffSenderPendingLocked(sender)...)
		senders = append(senders, sender)
	}
	t.mu.Unlock()
	s.mu.Unlock()
	for _, sender := range senders {
		sender.cancel()
	}
	closeDiffWaiters(waiters)
	return callbacks
}

func mergeDiffJobContext(senderCtx, regCtx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(senderCtx)
	if regCtx == nil || regCtx.Done() == nil {
		return ctx, cancel
	}
	if regCtx.Err() != nil {
		cancel()
		return ctx, cancel
	}
	stop := context.AfterFunc(regCtx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func (t *checkoutTracker) processDiffJob(sender *diffSender, job diffDeliveryJob) {
	if t == nil {
		return
	}
	ctx, release := mergeDiffJobContext(sender.ctx, job.regCtx)
	defer release()
	if ctx.Err() != nil || t.isClosed() {
		return
	}
	s := t.srv
	s.mu.Lock()
	ds, ok := t.diffSubs[job.subID]
	if !ok || ds.sink != job.sink || ds.generation != job.generation || ds.delivered >= job.res.Revision {
		s.mu.Unlock()
		return
	}
	sent := make(map[string]uint64, len(t.diffSent[job.subID]))
	for path, revision := range t.diffSent[job.subID] {
		sent[path] = revision
	}
	lastDelivered := ds.delivered
	s.mu.Unlock()
	if ctx.Err() != nil || t.isClosed() {
		return
	}
	if checker := s.scopeCheckerForSink(job.sink); checker != nil && !checker.allowsPath(job.cwd) {
		return
	}

	res := job.res
	var diffErr *gitdiff.Error
	if res.Err != nil {
		diffErr = &gitdiff.Error{Code: "UNKNOWN", Message: res.Err.Error()}
	}
	// Changed only describes what moved since the immediately previous engine revision. Whenever
	// this pane skipped a revision (coalesced pending, failed delivery, or a late join), sending all
	// current bodies is the only way to know no changed file or delete/re-add was missed.
	fullBodies := job.fullBodies || res.Revision != lastDelivered+1
	moved := make(map[string]bool, len(res.Changed))
	for _, path := range res.Changed {
		moved[path] = true
	}
	entries := make([]string, 0, len(res.Files))
	present := make(map[string]bool, len(res.Files))
	var changed []workspace.ParsedDiffFile
	for _, file := range res.Files {
		entries = append(entries, file.Path)
		present[file.Path] = true
		if fullBodies {
			changed = append(changed, file)
			continue
		}
		_, seen := sent[file.Path]
		if !seen || moved[file.Path] {
			changed = append(changed, file)
		}
	}
	begin, err := gitdiff.EncodeBegin(job.subID, gitdiff.BeginHeader{
		Revision: res.Revision,
		Cwd:      job.cwd,
		Compare:  job.compare,
		Resolved: res.Resolved,
		Entries:  entries,
		Error:    diffErr,
	})
	if err != nil {
		return
	}
	bodies, err := gitdiff.EncodeBodies(job.subID, changed)
	if err != nil {
		return
	}
	end, err := gitdiff.EncodeEnd(job.subID, gitdiff.EndTrailer{
		Revision:     res.Revision,
		Omitted:      res.Omitted,
		DiffTooLarge: res.DiffTooLarge,
		Error:        diffErr,
	})
	if err != nil {
		return
	}
	stillCurrent := func() bool {
		if t.isClosed() {
			return false
		}
		s.mu.Lock()
		cur, ok := t.diffSubs[job.subID]
		valid := ok && cur.sink == job.sink && cur.generation == job.generation
		s.mu.Unlock()
		return valid
	}
	for _, frame := range [][]byte{begin, bodies, end} {
		if ctx.Err() != nil || !stillCurrent() {
			return
		}
		if err := job.sink.SendBinary(ctx, frame); err != nil {
			return
		}
	}
	s.mu.Lock()
	updated := false
	if cur, ok := t.diffSubs[job.subID]; ok && cur.sink == job.sink && cur.generation == job.generation {
		cur.delivered = res.Revision
		t.diffSubs[job.subID] = cur
		if current := t.diffSent[job.subID]; current != nil {
			for path := range current {
				if !present[path] {
					delete(current, path)
				}
			}
			for _, file := range changed {
				current[file.Path] = res.Revision
			}
		}
		updated = true
	}
	s.mu.Unlock()
	if updated && !t.isClosed() {
		// Derived checkout facts belong to the comparison, not one pane: one pane's context
		// cancellation must not mark a revision refreshed for every other pane.
		t.refreshDiffCheckoutFactsContext(t.ctx, job.key, res.Revision)
	}
}

// refreshDiffCheckoutFactsContext keeps the facts derived from the same comparison honest when it
// moves: the checkout's dirty/branch push and the composer's diff stat. One revision is refreshed
// once, however many panes share it. The tracker owns the context so a canceled pane cannot claim
// a revision without completing its refresh for the other panes.
func (t *checkoutTracker) refreshDiffCheckoutFactsContext(_ context.Context, key gitdiff.Key, revision uint64) {
	if t == nil || t.isClosed() {
		return
	}
	ctx := t.ctx
	if ctx.Err() != nil {
		return
	}
	s := t.srv
	s.mu.Lock()
	if t.diffRefreshed == nil {
		t.diffRefreshed = make(map[gitdiff.Key]uint64)
	}
	if t.diffRefreshed[key] >= revision {
		s.mu.Unlock()
		return
	}
	t.diffRefreshed[key] = revision
	s.mu.Unlock()
	if ctx.Err() != nil || t.isClosed() {
		return
	}
	t.broadcastCheckoutStatusIfChanged(ctx, key.Cwd)
	if ctx.Err() != nil || t.isClosed() {
		return
	}
	// The composer's diff pill reads the workspace descriptor, and the descriptor is only pushed
	// when something re-sends the workspace. Watching the checkout is exactly the moment the user
	// is editing files, so it is where the stat has to be kept honest.
	t.refreshCheckoutDiffStat(ctx, key.Cwd)
}

// PollSubscriptionsOnce checks active file subscriptions and drops the ones whose pane is gone.
//
// Git comparisons are not polled here: the diff engine recomputes one on invalidation and delivers
// every revision, so a pane's cost is one git read per actual change instead of one per second.
func (t *checkoutTracker) PollSubscriptionsOnce(ctx context.Context) {
	if t == nil {
		return
	}
	s := t.srv
	s.mu.Lock()
	fSubs := make([]fileSubscription, 0, len(s.fileSubs))
	for _, fs := range s.fileSubs {
		if s.connections[fs.sink] {
			fSubs = append(fSubs, fs)
		} else {
			delete(s.fileSubs, fs.id)
		}
	}
	var deadDiff []diffSubscription
	for _, ds := range t.diffSubs {
		if !s.connections[ds.sink] {
			delete(t.diffSubs, ds.id)
			delete(t.diffSent, ds.id)
			deadDiff = append(deadDiff, ds)
		}
	}
	var deadSenders []*diffSender
	var deadWaiters []chan struct{}
	t.mu.Lock()
	for key, sender := range t.senders {
		if s.connections[key.sink] {
			continue
		}
		delete(t.senders, key)
		deadWaiters = append(deadWaiters, takeDiffSenderPendingLocked(sender)...)
		deadSenders = append(deadSenders, sender)
	}
	t.mu.Unlock()
	s.mu.Unlock()
	for _, sender := range deadSenders {
		sender.cancel()
	}
	closeDiffWaiters(deadWaiters)
	for _, ds := range deadDiff {
		if ds.sub != nil {
			ds.sub.Unsubscribe()
		}
	}

	for _, fs := range fSubs {
		full := filepath.Join(fs.cwd, fs.path)
		info, statErr := os.Stat(full)
		if statErr != nil {
			// The file is gone or unreadable. Skipping here is what made a deletion silent: the pane kept showing
			// the document and the next save recreated the file without ever telling the user it had vanished.
			// Only report once per transition, which the stamp comparison covers.
			if fs.stamp == "" {
				continue
			}
			s.mu.Lock()
			if cur, ok := s.fileSubs[fs.id]; ok {
				cur.stamp = ""
				s.fileSubs[fs.id] = cur
			}
			s.mu.Unlock()
			_ = s.sendSessionMsg(ctx, fs.sink, "fs.file.update", map[string]any{
				"subscriptionId": fs.id,
				"version":        workspace.StatFileVersion(fs.cwd, fs.path),
			})
			continue
		}
		stamp := fmt.Sprintf("%d:%d", info.ModTime().UnixNano(), info.Size())
		if stamp == fs.stamp {
			// Unchanged since the last poll; no read needed.
			continue
		}
		fc, err := workspace.ReadFile(fs.cwd, fs.path)
		if err != nil {
			// The file was deleted, became a directory, or lost its permissions. The pane still needs to know:
			// without an update it keeps showing a document that no longer exists, and the user's next save
			// silently recreates it instead of being told what happened.
			version := workspace.StatFileVersion(fs.cwd, fs.path)
			if version.Revision == fs.lastVersion && version.Status != "missing" {
				continue
			}
			s.mu.Lock()
			if cur, ok := s.fileSubs[fs.id]; ok {
				cur.lastVersion = version.Revision
				cur.stamp = stamp
				s.fileSubs[fs.id] = cur
			}
			s.mu.Unlock()
			_ = s.sendSessionMsg(ctx, fs.sink, "fs.file.update", map[string]any{
				"subscriptionId": fs.id,
				"version":        version,
			})
			continue
		}
		if fc.Revision == fs.lastVersion {
			// Same revision despite a new stamp (a touched file, or a write that was undone):
			// remember the stamp so the next poll does not read it again.
			s.mu.Lock()
			if cur, ok := s.fileSubs[fs.id]; ok {
				cur.stamp = stamp
				s.fileSubs[fs.id] = cur
			}
			s.mu.Unlock()
			continue
		}
		s.mu.Lock()
		if cur, ok := s.fileSubs[fs.id]; ok {
			cur.lastVersion = fc.Revision
			cur.stamp = stamp
			s.fileSubs[fs.id] = cur
		}
		s.mu.Unlock()
		// `version` is the FileVersion union (status/cwd/path/size/modifiedAt), not a bare revision string. Sending
		// the string made every update fail validation, so no file pane ever learned that its file had changed on
		// disk — the "changed on disk" callout and its reload/overwrite actions were unreachable.
		_ = s.sendSessionMsg(ctx, fs.sink, "fs.file.update", map[string]any{
			"subscriptionId": fs.id,
			"version": workspace.FileVersion{
				Status:     "ready",
				Cwd:        fs.cwd,
				Path:       fs.path,
				Size:       fc.Size,
				ModifiedAt: fc.ModifiedAt,
				Revision:   fc.Revision,
			},
		})
	}
}

// broadcastCheckoutStatusIfChanged pushes checkout status when its dirty/branch facts move.
//
// Called from the file-subscription poller and from the diff engine's delivery, so it only runs
// for checkouts some pane is watching. Pushing for every live workspace on a timer costs one
// `git status` per workspace per tick.
func (t *checkoutTracker) broadcastCheckoutStatusIfChanged(ctx context.Context, cwd string) {
	if t == nil || ctx.Err() != nil || t.isClosed() {
		return
	}
	s := t.srv
	st := workspace.GetCheckoutStatus(ctx, cwd, "")
	if ctx.Err() != nil || t.isClosed() {
		return
	}
	dirty := st.IsDirty != nil && *st.IsDirty
	branch := ""
	if st.CurrentBranch != nil {
		branch = *st.CurrentBranch
	}
	cwd = workspace.CanonicalCwd(cwd)
	fingerprint := branch + "|" + fmt.Sprint(dirty) + "|" + fmt.Sprint(st.IsGit)

	s.mu.Lock()
	if t.checkoutStatusFingerprints == nil {
		t.checkoutStatusFingerprints = make(map[string]string)
	}
	previous, seen := t.checkoutStatusFingerprints[cwd]
	t.checkoutStatusFingerprints[cwd] = fingerprint
	s.mu.Unlock()
	// The workspace descriptor carries the same facts, and the app reads the command center's branch
	// from it. Refreshing the cache here keeps one git read feeding both pushes.
	t.storeCheckoutGitRuntimeFromStatusContext(ctx, cwd, st)
	if seen && previous == fingerprint {
		return
	}
	t.whileOpen(func() {
		s.broadcastSessionMsgContext(t.ctx, "checkout_status_update", st)
	})
}

// RenderASCIIQRCode renders a scannable QR code as UTF-8 half blocks, mirroring
// packages/server/src/server/pairing-qr.ts (which uses the `qrcode` npm package with
// type:"utf8", margin:4). Both produce the same kind of terminal-artifact: a real QR
// matrix, not a decorative pattern.
func RenderASCIIQRCode(data string) (string, error) {
	qr, err := qrcode.New(data, qrcode.Medium)
	if err != nil {
		return "", err
	}
	qr.DisableBorder = false
	// Bitmap() includes the quiet zone; pair rows into half blocks so the output stays
	// roughly square in a terminal (two vertical pixels per character cell).
	grid := qr.Bitmap()
	const margin = 4
	rows := make([][]bool, 0, len(grid)+margin*2)
	for i := 0; i < margin; i++ {
		rows = append(rows, make([]bool, len(grid[0])+margin*2))
	}
	for _, row := range grid {
		padded := make([]bool, len(row)+margin*2)
		copy(padded[margin:], row)
		rows = append(rows, padded)
	}
	for i := 0; i < margin; i++ {
		rows = append(rows, make([]bool, len(grid[0])+margin*2))
	}

	var sb strings.Builder
	for r := 0; r < len(rows); r += 2 {
		for c := 0; c < len(rows[0]); c++ {
			top := rows[r][c]
			bottom := false
			if r+1 < len(rows) {
				bottom = rows[r+1][c]
			}
			switch {
			case top && bottom:
				sb.WriteString("█")
			case top:
				sb.WriteString("▀")
			case bottom:
				sb.WriteString("▄")
			default:
				sb.WriteString(" ")
			}
		}
		sb.WriteString("\n")
	}
	return sb.String(), nil
}

// FilterAndSortAgents applies searchQuery, status/provider/workspaceId/labels filtering, sorting, and cursor pagination.
func (s *Server) filterAndSortAgents(records []store.AgentRecord, searchQuery string, filter map[string]any, sortField string, limit int, cursor string) ([]store.AgentRecord, bool, *string) {
	q := strings.ToLower(strings.TrimSpace(searchQuery))
	var wsFilter, provFilter, statusFilter string
	if filter != nil {
		wsFilter, _ = filter["workspaceId"].(string)
		provFilter, _ = filter["provider"].(string)
		statusFilter, _ = filter["status"].(string)
	}

	filtered := make([]store.AgentRecord, 0, len(records))
	for _, r := range records {
		if wsFilter != "" && r.WorkspaceID != wsFilter {
			continue
		}
		if provFilter != "" && r.Provider != provFilter {
			continue
		}
		if statusFilter != "" && r.LastStatus != statusFilter {
			continue
		}
		filtered = append(filtered, r)
	}

	// Ranked search over the four names a session carries (workspace, title, branch, project),
	// replacing a plain substring test: containment cannot answer "stripe main" across two
	// different fields, and gives no relevance order to merge several hosts' pages by.
	if q != "" {
		filtered = rankAgentsBySearch(filtered, q, func(rec store.AgentRecord) map[string]any {
			return s.buildProjectPlacementForRecord(rec)
		})
	}

	// The sort specification is part of the cursor contract; normalize it once so the encoder
	// and the comparator cannot disagree.
	effectiveSort := sortField
	if effectiveSort != "created_at" && effectiveSort != "title" {
		effectiveSort = "last_activity_at"
	}
	effectiveDirection := "desc"
	if effectiveSort == "title" {
		effectiveDirection = "asc"
	}

	switch sortField {
	case "created_at":
		sort.Slice(filtered, func(i, j int) bool { return filtered[i].CreatedAt > filtered[j].CreatedAt })
	case "title":
		sort.Slice(filtered, func(i, j int) bool {
			var ti, tj string
			if filtered[i].Title != nil {
				ti = *filtered[i].Title
			}
			if filtered[j].Title != nil {
				tj = *filtered[j].Title
			}
			return ti < tj
		})
	default:
		sort.Slice(filtered, func(i, j int) bool { return filtered[i].UpdatedAt > filtered[j].UpdatedAt })
	}

	// The cursor names the sort key and the row it belongs to, so the next page continues from
	// that row. An offset would shift whenever an agent finishes or a new one appears between
	// fetches, which shows a duplicate and hides whatever fell into the gap.
	sortSpec := []cursorSort{{Key: effectiveSort, Direction: effectiveDirection}}
	keyOf := agentSortValue(effectiveSort)

	startIdx := 0
	if cursor != "" {
		decoded, err := decodeCursor(cursor, sortSpec)
		if err != nil {
			return []store.AgentRecord{}, false, nil
		}
		for i, rec := range filtered {
			cmp := compareCursorValue(keyOf(rec), decoded.Values[effectiveSort], effectiveDirection)
			if cmp < 0 || (cmp == 0 && rec.ID <= decoded.ID) {
				continue
			}
			startIdx = i
			break
		}
		if startIdx == 0 {
			// The cursor row is no longer present (deleted, or filtered out): fall back to a
			// scan for anything sorting after it rather than silently restarting at the top.
			startIdx = len(filtered)
			for i, rec := range filtered {
				cmp := compareCursorValue(keyOf(rec), decoded.Values[effectiveSort], effectiveDirection)
				if cmp > 0 || (cmp == 0 && rec.ID > decoded.ID) {
					startIdx = i
					break
				}
			}
		}
	}
	if startIdx > 0 {
		filtered = filtered[startIdx:]
	}

	hasMore := false
	var nextCursor *string
	if limit > 0 && len(filtered) > limit {
		hasMore = true
		last := filtered[limit-1]
		nc := encodeCursor(last.ID, map[string]any{effectiveSort: keyOf(last)}, sortSpec)
		nextCursor = &nc
		filtered = filtered[:limit]
	}
	return filtered, hasMore, nextCursor
}

// agentSortValue reads the value a sort key compares on.
func agentSortValue(key string) func(store.AgentRecord) any {
	switch key {
	case "created_at":
		return func(rec store.AgentRecord) any { return rec.CreatedAt }
	case "title":
		return func(rec store.AgentRecord) any {
			if rec.Title == nil {
				return nil
			}
			return *rec.Title
		}
	default:
		return func(rec store.AgentRecord) any { return lastActivityOf(rec) }
	}
}

// providerSnapshotTag returns the authoritative ETag-style tag for the host provider snapshot.
// Snapshot versions come from providerCatalog entries alone, matching `snapshotHash` and
// `ifNoneMatch` on the wire.
func (s *Server) providerSnapshotTag() string {
	catalog, _ := s.cachedProviderCatalogState("")
	if catalog == nil {
		return ""
	}
	return catalog.hash
}

// filePollInterval is how often an open file subscription re-stats its path. Checkout facts and
// diffs are event-driven; this tick is only for fs.file.update, whose version is a file revision
// rather than a git comparison.
const filePollInterval = time.Second

// startFilePoller runs PollSubscriptionsOnce until the server closes.
func (s *Server) startFilePoller() {
	s.bgWg.Add(1)
	go func() {
		defer s.bgWg.Done()
		ticker := time.NewTicker(filePollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-s.pollStop:
				return
			case <-ticker.C:
				// A panic in one poll must not end the loop: the goroutine would die silently, the daemon
				// would keep serving, and every subscription would stop updating with nothing to show for
				// it. Node guards this with a liveness canary; Go polls on a timer, so the equivalent guard
				// is to survive the tick.
				s.runPollTick()
			}
		}
	}()
	s.startWorkspacePlacementPoller()
}

// workspacePlacementInterval is how often git facts are re-read for every live workspace.
// The node daemon uses five minutes: frequent enough that a branch switched in a terminal shows
// up, rare enough that a large workspace list is not spawning git processes constantly.
const workspacePlacementInterval = 5 * time.Minute

// startWorkspacePlacementPoller re-derives each workspace's kind/branch from disk on a timer.
//
// Git facts belong to the checkout, not to the record. Without this, switching branches outside
// the app leaves the sidebar showing the old branch until a full page reload, and a directory
// that became a repository stays classified as a plain directory forever.
func (s *Server) startWorkspacePlacementPoller() {
	s.bgWg.Add(1)
	go func() {
		defer s.bgWg.Done()
		ticker := time.NewTicker(workspacePlacementInterval)
		defer ticker.Stop()
		for {
			select {
			case <-s.pollStop:
				return
			case <-ticker.C:
				// Guarded for the same reason as the fast poll: a panic here would end the goroutine and
				// workspace git facts would stop updating, silently.
				s.runPlacementTick()
			}
		}
	}()
}

// persistTerminalSessions writes the tab list so a restart can recreate it.
//
// Only metadata: a shell process cannot be brought back, and restoring a previous run's pid would
// attach the UI to a process that is not there.
func (s *Server) persistTerminalSessions() {
	s.mu.Lock()
	sessions := make([]terminal.PersistedTerminalSession, 0, len(s.terminals))
	for _, t := range s.terminals {
		sessions = append(sessions, terminal.PersistedTerminalSession{
			ID:          t.ID,
			Cwd:         t.Cwd,
			WorkspaceID: t.WorkspaceID,
			Name:        t.Name,
		})
	}
	s.mu.Unlock()
	_ = terminal.SavePersistedTerminals(s.homeDir, sessions)
}

// nullableReason renders an absent attention reason as null.
//
// The protocol field is nullable and the client reads null as "nothing to show"; an empty string
// would render an empty badge.
func nullableReason(reason string) any {
	if strings.TrimSpace(reason) == "" {
		return nil
	}
	return reason
}

// restorePersistedTerminals recreates the terminal tabs recorded by a previous run.
//
// Each restored terminal is a fresh shell under the original id: the process and its scrollback
// cannot be recovered, but keeping the id means the client's saved layout references still
// resolve instead of leaving empty panels.
func (s *Server) restorePersistedTerminals() {
	sessions := terminal.LoadPersistedTerminals(s.homeDir)
	if len(sessions) == 0 {
		return
	}

	restored := make([]terminal.PersistedTerminalSession, 0, len(sessions))
	for _, record := range sessions {
		// A directory that no longer exists cannot host a shell; keeping the tab would give the
		// user a terminal that fails to start when they click it.
		if info, err := os.Stat(record.Cwd); err != nil || !info.IsDir() {
			continue
		}
		created, err := terminal.StartSession(terminal.StartOptions{
			ID:          record.ID,
			Name:        record.Name,
			Cwd:         record.Cwd,
			WorkspaceID: record.WorkspaceID,
			Command:     s.resolveTerminalCommand(record.Command),
			Args:        record.Args,
			ActivityURL: s.terminalActivityURL(),
			OnActivityChange: func(_state, reason string) {
				s.terminalActivityChanged(record.ID, record.Cwd, record.WorkspaceID, reason)
			},
		})
		if err != nil {
			continue
		}
		s.registerTerminalSession(created)
		restored = append(restored, record)
	}

	// Rewrite the file with what actually came back, so a terminal that failed to start is not
	// retried on every restart forever.
	_ = terminal.SavePersistedTerminals(s.homeDir, restored)
	if len(restored) > 0 {
		fmt.Fprintf(os.Stderr, "restored %d terminal tab(s)\n", len(restored))
	}
}

// registerTerminalSession inserts a session and its id under one lock.
//
// Every path that allocates a slot must use this (ensureTerminalSlot honors a slot the client
// chose and registers its id itself). Restore used to pick slots from 1 while create used
// len(s.terminals), so the first tab created after a restart overwrote the last restored session
// — and with the id map in place, input for that restored tab then reached the new shell. One
// allocator for every allocated slot makes the slot and the id agree by construction.
func (s *Server) registerTerminalSession(sess *terminal.Session) uint8 {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := s.freeTerminalSlotLocked()
	s.terminals[slot] = sess
	s.terminalSlotsByID[sess.ID] = slot
	return slot
}

// freeTerminalSlotLocked returns the first free slot. The caller must hold s.mu.
func (s *Server) freeTerminalSlotLocked() uint8 {
	for slot := 0; slot < 256; slot++ {
		if _, taken := s.terminals[uint8(slot)]; !taken {
			return uint8(slot)
		}
	}
	// Slots are a single byte; a 257th simultaneous terminal reuses 0 rather than vanishing.
	return 0
}

// runPollTick runs one subscription poll, surviving a panic.
//
// The recover is the whole point: without it a nil map or a closed channel deep inside the poll ends the
// goroutine, and the symptom is subscriptions that quietly stop — no error, no log, nothing to search for.
// Recovering logs instead, so the failure is at least visible in daemon.log.
func (s *Server) runPollTick() {
	defer func() {
		if recovered := recover(); recovered != nil {
			fmt.Fprintf(os.Stderr, "subscription poll panicked: %v\n%s\n", recovered, debug.Stack())
		}
	}()
	ctx, cancel := context.WithTimeout(s.trackerLifecycleContext(), 10*time.Second)
	defer cancel()
	s.PollSubscriptionsOnce(ctx)
}

// runPlacementTick re-reads workspace git facts and archives merged worktrees, surviving a panic.
//
// One recover per tick rather than per step: the two steps share the same failure surface (a workspace record
// read, a git call), and a panic in the first would otherwise skip the second for the rest of the process's
// life without any indication.
func (s *Server) runPlacementTick() {
	defer func() {
		if recovered := recover(); recovered != nil {
			fmt.Fprintf(os.Stderr, "workspace placement poll panicked: %v\n%s\n", recovered, debug.Stack())
		}
	}()

	base := s.trackerLifecycleContext()
	ctx, cancel := context.WithTimeout(base, 60*time.Second)
	s.reconcileAllWorkspacePlacements(ctx)
	cancel()

	// A branch switched or committed to from a terminal moves the checkout's PR lookup; this is
	// where the daemon notices it for checkouts no diff pane is watching.
	sctx, scancel := context.WithTimeout(base, 2*time.Minute)
	s.syncPRStatusTargets(sctx)
	scancel()

	// Checking for merged PRs rides the same slow tick: a forge call per workspace per minute would be
	// abusive, and the user does not need archiving to happen faster than the sidebar refresh.
	if s.autoArchiveEnabled() {
		actx, acancel := context.WithTimeout(base, 120*time.Second)
		s.runAutoArchivePass(actx)
		acancel()
	}
}

// pushProviderSnapshot rebuilds the provider catalog and broadcasts it. Every open settings sheet
// renders from it, so a catalog change has to reach them without a manual refresh; `only` narrows
// the push to the cards a caller touched. The push omits requestId because it answers no request.
//
// Each provider publishes as soon as it settles. A host refresh also refreshes that provider in
// cached workspace scopes. Workspace-scoped providers discover in their own cwd; global
// providers bind the same fresh result without launching again. Confirmed missing scopes are pruned.
func (s *Server) pushProviderSnapshot(ctx context.Context, cfg map[string]any, only []string, cwd string) bool {
	probeCtx, finish := s.beginCheckoutProbe(ctx, cwd)
	// An archived scope is no longer a client of discovery. Don't retry or
	// publish a partial result when archive interrupts an in-flight build.
	if finish == nil {
		return true
	}
	defer finish()
	ctx = probeCtx
	s.invalidateChangedGooseCatalogs()
	s.recordProviderCatalogRefresh(only)
	if providerCatalogKey(cwd) != "" {
		_, current := s.rebuildProviderCatalogFor(ctx, cfg, cwd, only)
		if ctx.Err() == context.Canceled {
			return true
		}
		return current
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.backgroundContext(), cancel)
	defer stop()
	defer cancel()
	s.providerCatalogMu.Lock()
	if s.providerCatalogCacheClosed || ctx.Err() != nil {
		s.providerCatalogMu.Unlock()
		return false
	}
	if s.providerCatalogInvalidated == nil {
		s.providerCatalogInvalidated = make(chan struct{})
	}
	invalidated := s.providerCatalogInvalidated
	s.providerCatalogMu.Unlock()
	scopes := s.pruneProviderCatalogWorkspaces(ctx, invalidated)
	if len(only) == 0 {
		for _, entry := range s.buildCatalog(cfg, nil).entries {
			if id, ok := entry["provider"].(string); ok {
				only = append(only, id)
			}
		}
	}
	results := make(chan bool, len(only))
	seen := make(map[string]bool, len(only))
	for _, id := range only {
		if seen[id] {
			continue
		}
		seen[id] = true
		go func() {
			// Populate shared global catalogs before binding workspaces. Each scoped provider walks
			// its workspaces serially; independent providers remain parallel within the probe limit.
			current := s.refreshProviderCatalogEntry(ctx, cfg, "", id, catalogRefreshManual, invalidated)
			reason := catalogRefreshManual
			if providerCatalogIsGlobal(cfg, id) {
				reason = catalogRefreshReuse
			}
			for _, scope := range scopes {
				scopeCtx, done := s.beginCheckoutProbe(ctx, scope)
				if done == nil {
					continue
				}
				updated := s.refreshProviderCatalogEntry(scopeCtx, cfg, scope, id, reason, invalidated)
				done()
				if scopeCtx.Err() == context.Canceled {
					updated = false
				}
				current = current || updated
			}
			results <- current
		}()
	}
	committed := false
	for range seen {
		current := <-results
		committed = committed || current
	}
	return committed
}

func (s *Server) broadcastProviderSnapshot(cwd string) bool {
	s.providerCatalogPublishMu.Lock()
	defer s.providerCatalogPublishMu.Unlock()
	s.providerCatalogMu.Lock()
	current := s.providerCatalogs[providerCatalogKey(cwd)]
	closed := s.providerCatalogCacheClosed
	s.providerCatalogMu.Unlock()
	if closed || current == nil {
		return false
	}
	// Announce the complete current scope, not the provider that triggered this refresh.
	// Both the app cache and the SDK replace a scope when they resolve an announcement.
	// Reuse the catalog identity/freshness and let observed clients pull its compact body;
	// independent provider completions must not each serialize the whole model catalog.
	payload := map[string]any{
		"generatedAt":  current.generatedAt,
		"entries":      []any{},
		"snapshotHash": current.hash,
		"fetchedAt":    current.fetchedAt,
	}
	if key := providerCatalogKey(cwd); key != "" {
		payload["cwd"] = key
	}
	s.broadcastSessionMsg("providers_snapshot_update", payload)
	return true
}

// patchTouchesProviders reports whether a config patch can change the provider catalog. A removal
// counts even when the patch carries no providers map, which is the shape the settings page sends
// when the user deletes a provider.
func patchTouchesProviders(patch map[string]any) bool {
	_, hasProviders := patch["providers"]
	_, hasRemovals := patch["removeProviders"]
	_, hasGeneration := patch["metadataGeneration"]
	return hasProviders || hasRemovals || hasGeneration
}

// providersFromConfig is a read-only effective view. Persist patches against the raw config,
// never this projection, so inherited launch settings do not become overrides.
func providersFromConfig(cfg map[string]any) map[string]any {
	configured, _ := cfg["providers"].(map[string]any)
	return providers.EffectiveProviderConfigs(configured)
}
