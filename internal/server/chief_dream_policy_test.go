package server

import (
	"slices"
	"testing"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
)

// A Dream run is a Pi session narrowed to read, write and edit, writing only its memory. The
// policy travels with the throwaway Dream agent, and an ordinary Chief turn carries none.
func TestDreamRunIsNarrowedToTheMemoryItMayWrite(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	ws := chiefWorkspaceForModelTest(t, srv)

	dreamRec := srv.chief.newDreamAgentRecord(ws)
	if dreamRec.Labels[agentlabels.ChiefDreamSessionLabel] != "true" {
		t.Fatalf("Dream agent labels = %#v, want the Dream marker", dreamRec.Labels)
	}
	if dreamRec.Labels[agentlabels.ChiefEphemeralSessionLabel] != "true" {
		t.Fatalf("Dream agent labels = %#v, want an ephemeral session", dreamRec.Labels)
	}
	policy := chiefDreamToolPolicy(dreamRec, sdk.ProtocolPiRPC)
	if policy == nil {
		t.Fatal("a Dream run started without a write policy")
	}
	if policy.Root != dreamRec.Cwd {
		t.Fatalf("policy root = %q, want the agent working directory %q", policy.Root, dreamRec.Cwd)
	}
	if want := []string{"read", "write", "edit"}; !slices.Equal(policy.Tools, want) {
		t.Fatalf("policy tools = %v, want %v", policy.Tools, want)
	}
	if want := chief.DreamWritableFiles(); !slices.Equal(policy.WritableFiles, want) {
		t.Fatalf("policy writable files = %v, want %v", policy.WritableFiles, want)
	}
	if want := chief.DreamWritableDirs(); !slices.Equal(policy.WritableDirs, want) {
		t.Fatalf("policy writable dirs = %v, want %v", policy.WritableDirs, want)
	}

	if p := chiefDreamToolPolicy(srv.chief.newEphemeralAgentRecord(ws, ""), sdk.ProtocolPiRPC); p != nil {
		t.Fatalf("an ordinary Chief turn carried a write policy: %+v", p)
	}
}

// A Dream run on a protocol that cannot carry the guard gets no policy: it keeps its tools and is
// verified after the fact instead of being refused.
func TestDreamRunOnAnotherProtocolCarriesNoPolicy(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	ws := chiefWorkspaceForModelTest(t, srv)

	rec := srv.chief.newDreamAgentRecord(ws)
	rec.Provider = "opencode"
	if p := chiefDreamToolPolicy(rec, sdk.ProtocolOpenCodeHTTP); p != nil {
		t.Fatalf("a Dream run on opencode carried a write policy: %+v", p)
	}
}
