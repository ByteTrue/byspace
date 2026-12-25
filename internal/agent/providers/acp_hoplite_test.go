package providers

import (
	"os"
	"reflect"
	"sync"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestHopliteCatalogNeverProvisionsGlobalSession(t *testing.T) {
	config, capture := optionalACPConfig(t, "hoplite", "")
	catalog, err := FetchACPProviderCatalog(t.Context(), "hoplite", config, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Models) != 0 || len(catalog.Modes) != 0 {
		t.Fatalf("global catalog = %+v", catalog)
	}
	if _, err := os.Stat(capture); !os.IsNotExist(err) {
		t.Fatalf("global catalog started Hoplite: %v", err)
	}
	if _, err := FetchACPProviderCatalog(t.Context(), "hoplite", config, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	requests := optionalACPRequests(t, capture)
	found := false
	for _, request := range requests {
		if request["method"] == "session/new" {
			found = true
		}
	}
	if !found {
		t.Fatal("workspace catalog did not open a native session")
	}
}

func TestHopliteGlobalSnapshotHasNoPlaceholderCatalog(t *testing.T) {
	config, capture := optionalACPConfig(t, "hoplite", "")
	configured := map[string]any{"hoplite": config}
	for _, spec := range BuiltinProviders() {
		configured[spec.ID] = map[string]any{"enabled": false}
	}
	entries := BuildSnapshotEntries(func(id string) ProviderCatalog {
		catalog, err := FetchACPProviderCatalog(t.Context(), id, config, "")
		if err != nil {
			t.Fatal(err)
		}
		return catalog
	}, "", configured)
	for _, entry := range entries {
		if entry["provider"] != "hoplite" {
			continue
		}
		models, _ := entry["models"].([]sdk.CatalogModel)
		modes, _ := entry["modes"].([]ModeDefinition)
		if len(models) != 0 || len(modes) != 0 {
			t.Fatalf("global placeholders = %+v", entry)
		}
		if _, err := os.Stat(capture); !os.IsNotExist(err) {
			t.Fatalf("global snapshot provisioned a workspace: %v", err)
		}
		return
	}
	t.Fatal("configured Hoplite was missing")
}

func TestHopliteProvisioningUpdatesOneRowPerRun(t *testing.T) {
	session, _ := optionalACPSession(t, "hoplite", "")
	var mu sync.Mutex
	var labels []string
	unsubscribe := session.OnEvent(func(event map[string]any) {
		if event["type"] != "byspace_stream_timeline" {
			return
		}
		item, ok := event["item"].(sdk.TimelineItem)
		if !ok || item.Type != "tool_call" {
			return
		}
		detail, _ := item.Detail.(map[string]any)
		label, _ := detail["label"].(string)
		mu.Lock()
		defer mu.Unlock()
		if seq, _ := event["seq"].(int); seq < 1 {
			labels = append(labels, "invalid sequence")
		}
		labels = append(labels, label)
	})
	defer unsubscribe()
	if err := session.Prompt(t.Context(), "provision", nil); err != nil {
		t.Fatal(err)
	}
	if err := session.WaitForFinish(t.Context()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(labels, []string{"Cloning repository", "configuring_workspace", "Workspace ready", "Next run"}) {
		t.Fatalf("live provisioning labels = %v", labels)
	}
	first := optionalACPTool(t, session, "hoplite-run-phase:run-1")
	detail, _ := first.Detail.(map[string]any)
	if first.Name != "Hoplite workspace" || first.Status != "completed" || detail["label"] != "Workspace ready" {
		t.Fatalf("completed provisioning = %+v", first)
	}
	second := optionalACPTool(t, session, "hoplite-run-phase:run-2")
	detail, _ = second.Detail.(map[string]any)
	if second.Status != "running" || detail["label"] != "Next run" {
		t.Fatalf("next provisioning = %+v", second)
	}
	count := 0
	for _, entry := range session.Timeline() {
		if entry.Item.Type == "tool_call" {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("provisioning produced %d rows", count)
	}
}
