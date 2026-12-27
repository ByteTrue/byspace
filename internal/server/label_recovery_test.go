package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/store"
)

type labelCommitFixtureJournal struct {
	Version                int                     `json:"version"`
	Generation             string                  `json:"generation"`
	Seq                    int                     `json:"seq"`
	CatalogBeforeSHA256    string                  `json:"catalogBeforeSha256"`
	CatalogAfterSHA256     string                  `json:"catalogAfterSha256"`
	WorkspacesBeforeSHA256 string                  `json:"workspacesBeforeSha256"`
	WorkspacesAfterSHA256  string                  `json:"workspacesAfterSha256"`
	Catalog                store.LabelCatalog      `json:"catalog"`
	Workspaces             []store.WorkspaceRecord `json:"workspaces"`
}

func testFileSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeInterruptedLabelCommitFixture(t *testing.T, homeDir string) (store.LabelCatalog, store.WorkspaceRecord) {
	t.Helper()
	st := store.New(homeDir)
	_, workspace, err := st.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetWorkspaceLabelAssignment(workspace.WorkspaceID, store.LabelDefinition{Name: "Urgent", Color: "red"}, true); err != nil {
		t.Fatal(err)
	}
	beforeCatalog, err := st.LoadLabelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	beforeWorkspaces, err := st.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	labelsPath := filepath.Join(homeDir, home.LabelCatalogFile)
	workspacesPath := filepath.Join(homeDir, home.WorkspacesFile)
	labelsBefore, err := os.ReadFile(labelsPath)
	if err != nil {
		t.Fatal(err)
	}
	workspacesBefore, err := os.ReadFile(workspacesPath)
	if err != nil {
		t.Fatal(err)
	}

	targetCatalog := beforeCatalog
	targetCatalog.HeadSeq++
	targetCatalog.Labels = append(append([]store.LabelDefinition{}, beforeCatalog.Labels...), store.LabelDefinition{Name: "Frontend", Color: "sky"})
	targetWorkspaces := append([]store.WorkspaceRecord{}, beforeWorkspaces...)
	targetWorkspaces[0].Labels = append(append([]string{}, targetWorkspaces[0].Labels...), "Frontend")
	targetLabelsData, err := home.EncodeJSON(targetCatalog)
	if err != nil {
		t.Fatal(err)
	}
	targetWorkspacesData, err := home.EncodeJSON(targetWorkspaces)
	if err != nil {
		t.Fatal(err)
	}
	journal := labelCommitFixtureJournal{
		Version:                1,
		Generation:             beforeCatalog.Generation,
		Seq:                    targetCatalog.HeadSeq,
		CatalogBeforeSHA256:    testFileSHA256(labelsBefore),
		CatalogAfterSHA256:     testFileSHA256(targetLabelsData),
		WorkspacesBeforeSHA256: testFileSHA256(workspacesBefore),
		WorkspacesAfterSHA256:  testFileSHA256(targetWorkspacesData),
		Catalog:                targetCatalog,
		Workspaces:             targetWorkspaces,
	}
	journalData, err := home.EncodeJSON(journal)
	if err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(homeDir, home.LabelCommitFile)
	if err := home.WriteAtomic(journalPath, journalData, 0o600); err != nil {
		t.Fatal(err)
	}
	// Simulate the process exit after the workspace assignment write and before the catalog write.
	if err := home.WriteAtomic(workspacesPath, targetWorkspacesData, 0o600); err != nil {
		t.Fatal(err)
	}
	return beforeCatalog, targetWorkspaces[0]
}

func readSessionFramesUntil(t *testing.T, ctx context.Context, conn *websocket.Conn, wanted ...string) map[string]map[string]any {
	t.Helper()
	remaining := make(map[string]bool, len(wanted))
	for _, want := range wanted {
		remaining[want] = true
	}
	got := make(map[string]map[string]any, len(wanted))
	for len(remaining) > 0 {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read waiting for %v: %v", wanted, err)
		}
		var envelope struct {
			Type    string `json:"type"`
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if err := json.Unmarshal(data, &envelope); err != nil || envelope.Type != "session" {
			continue
		}
		if remaining[envelope.Message.Type] {
			got[envelope.Message.Type] = envelope.Message.Payload
			delete(remaining, envelope.Message.Type)
		}
	}
	return got
}

func TestServerRecoversInterruptedLabelCommitBeforePublishing(t *testing.T) {
	homeDir := t.TempDir()
	beforeCatalog, recoveredWorkspace := writeInterruptedLabelCommitFixture(t, homeDir)
	// Before the daemon starts, the files are visibly half-committed: the catalog is still at
	// the old revision while the workspace assignment already mentions the new label.
	rawCatalog, err := os.ReadFile(filepath.Join(homeDir, home.LabelCatalogFile))
	if err != nil {
		t.Fatal(err)
	}
	if testFileSHA256(rawCatalog) != testFileSHA256(mustEncodeLabelCatalog(t, beforeCatalog)) {
		t.Fatal("fixture did not leave the old catalog before startup")
	}
	if _, err := os.Stat(filepath.Join(homeDir, home.LabelCommitFile)); err != nil {
		t.Fatalf("fixture did not leave the commit journal: %v", err)
	}
	_ = recoveredWorkspace

	srv := newLabelSyncTestServer(t, homeDir)
	catalog, err := srv.Store().LoadLabelCatalog()
	if err != nil {
		t.Fatalf("load recovered catalog: %v", err)
	}
	if catalog.HeadSeq != beforeCatalog.HeadSeq+1 || catalog.Generation != beforeCatalog.Generation {
		t.Fatalf("recovered catalog revision = %+v, want seq %d generation %q", catalog, beforeCatalog.HeadSeq+1, beforeCatalog.Generation)
	}
	if len(catalog.Labels) != 2 {
		t.Fatalf("recovered catalog labels = %+v", catalog.Labels)
	}
	workspaces, err := srv.Store().ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 1 || !slices.Equal(workspaces[0].Labels, []string{"Urgent", "Frontend"}) {
		t.Fatalf("recovered workspaces = %+v", workspaces)
	}
	if _, err := os.Stat(filepath.Join(homeDir, home.LabelCommitFile)); !os.IsNotExist(err) {
		t.Fatalf("startup recovery left journal behind: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	reader := openLabelSyncClient(t, ctx, srv, "label-recovery-cursor")
	payload := sendLabelRequestAwait(t, ctx, reader, labelListRequest("recovered-list", map[string]any{
		"generation": beforeCatalog.Generation,
		"afterSeq":   beforeCatalog.HeadSeq,
	}), "workspace.label.list.response")
	labels, sync := labelListSyncPayload(t, payload)
	if sync["mode"] != "snapshot" || sync["headSeq"] != float64(beforeCatalog.HeadSeq+1) {
		t.Fatalf("old cursor response = %+v", payload)
	}
	if len(labels) != 2 {
		t.Fatalf("old cursor snapshot labels = %+v", labels)
	}

	sendSessionFrame(t, ctx, reader, map[string]any{"type": "workspace.list.request", "requestId": "recovered-workspaces"})
	kind, workspaceList := readSessionResponseForTestRequest(t, ctx, reader, "recovered-workspaces")
	if kind != "workspace.list.response" {
		t.Fatalf("workspace list response = %s %+v", kind, workspaceList)
	}
	entry := findWorkspaceEntry(t, workspaceList, recoveredWorkspace.WorkspaceID)
	if entry == nil {
		t.Fatalf("workspace entry missing from %+v", workspaceList)
	}
	rawLabels, _ := entry["labels"].([]any)
	workspaceLabels := make([]string, 0, len(rawLabels))
	for _, raw := range rawLabels {
		workspaceLabels = append(workspaceLabels, raw.(string))
	}
	if !slices.Equal(workspaceLabels, []string{"Urgent", "Frontend"}) {
		t.Fatalf("workspace list labels = %v", workspaceLabels)
	}

	subscriber := openLabelSyncClient(t, ctx, srv, "label-recovery-subscriber")
	sendLabelRequestAwait(t, ctx, subscriber, labelListRequest("subscribe", nil), "workspace.label.list.response")
	sendLabelRequestAwait(t, ctx, subscriber, map[string]any{
		"type": "workspace.list.request", "requestId": "subscribe-workspaces",
		"subscribe": map[string]any{},
	}, "workspace.list.response")
	writer := openLabelSyncClient(t, ctx, srv, "label-recovery-writer")
	_ = sendLabelRequestAwait(t, ctx, writer, map[string]any{
		"type":        "workspace.label.assignment.set.request",
		"requestId":   "assign-backend",
		"workspaceId": recoveredWorkspace.WorkspaceID,
		"label":       map[string]any{"name": "Backend", "color": "amber"},
		"assigned":    true,
	}, "workspace.label.assignment.set.response")
	frames := readSessionFramesUntil(t, ctx, subscriber, "workspace.label.update", "workspace_update")
	update := frames["workspace.label.update"]
	if update["generation"] != beforeCatalog.Generation || update["seq"] != float64(beforeCatalog.HeadSeq+2) {
		t.Fatalf("label update after recovery = %+v", update)
	}
	label, _ := update["label"].(map[string]any)
	if label["name"] != "Backend" || label["color"] != "amber" {
		t.Fatalf("label update payload = %+v", update)
	}
	workspaceUpdate := frames["workspace_update"]
	updatedWorkspace, _ := workspaceUpdate["workspace"].(map[string]any)
	rawUpdatedLabels, _ := updatedWorkspace["labels"].([]any)
	updatedLabels := make([]string, 0, len(rawUpdatedLabels))
	for _, raw := range rawUpdatedLabels {
		updatedLabels = append(updatedLabels, raw.(string))
	}
	if !slices.Equal(updatedLabels, []string{"Urgent", "Frontend", "Backend"}) {
		t.Fatalf("workspace update labels = %v", updatedLabels)
	}

	caughtUp := labelCursorReplay(t, ctx, srv, "label-recovery-catchup", "catchup", map[string]any{
		"generation": beforeCatalog.Generation,
		"afterSeq":   beforeCatalog.HeadSeq + 1,
	})
	caughtLabels, caughtSync := labelListSyncPayload(t, caughtUp)
	if caughtSync["mode"] != "changes" || caughtSync["headSeq"] != float64(beforeCatalog.HeadSeq+2) {
		t.Fatalf("post-recovery catch-up = %+v", caughtUp)
	}
	if len(caughtLabels) != 1 || caughtLabels[0]["name"] != "Backend" {
		t.Fatalf("post-recovery catch-up labels = %+v", caughtLabels)
	}
}

func mustEncodeLabelCatalog(t *testing.T, catalog store.LabelCatalog) []byte {
	t.Helper()
	data, err := home.EncodeJSON(catalog)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestServerRefusesStartupWhenLabelCommitRecoveryFails(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	writeInterruptedLabelCommitFixture(t, homeDir)
	labelsPath := filepath.Join(homeDir, home.LabelCatalogFile)
	workspacesPath := filepath.Join(homeDir, home.WorkspacesFile)
	journalPath := filepath.Join(homeDir, home.LabelCommitFile)
	// Replace the valid interrupted commit with evidence recovery cannot trust.
	corruptJournal := []byte("{")
	if err := os.WriteFile(journalPath, corruptJournal, 0o600); err != nil {
		t.Fatal(err)
	}
	labelsBefore, err := os.ReadFile(labelsPath)
	if err != nil {
		t.Fatal(err)
	}
	workspacesBefore, err := os.ReadFile(workspacesPath)
	if err != nil {
		t.Fatal(err)
	}

	srv, err := New(isolatedServerOptions(t, Options{HomeDir: homeDir, Version: "test"}))
	if err == nil {
		if srv != nil {
			_ = srv.Close()
		}
		t.Fatal("New succeeded despite an unrecoverable label commit")
	}
	if srv != nil {
		t.Fatal("New returned a server alongside the recovery error")
	}
	for _, file := range []struct {
		path string
		want []byte
	}{
		{labelsPath, labelsBefore},
		{workspacesPath, workspacesBefore},
		{journalPath, corruptJournal},
	} {
		got, readErr := os.ReadFile(file.path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(got) != string(file.want) {
			t.Fatalf("failed startup modified %s", filepath.Base(file.path))
		}
	}

	// Repairing the journal by removing it restores normal startup from the original files.
	if err := os.Remove(journalPath); err != nil {
		t.Fatal(err)
	}
	repaired := newLabelSyncTestServer(t, homeDir)
	catalog, err := repaired.Store().LoadLabelCatalog()
	if err != nil || catalog.HeadSeq != 1 || len(catalog.Labels) != 1 || catalog.Labels[0].Name != "Urgent" {
		t.Fatalf("repaired catalog = %+v, %v", catalog, err)
	}
}
