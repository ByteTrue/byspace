package providers

import (
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOMPAgentEndEmitsUsageUpdated(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{"tokens": map[string]any{"input": float64(10), "output": float64(4)}, "cost": float64(0.01)}}
	s := &OMPManagedSession{transport: transport, providerID: "omp", turnID: "turn-1", status: "running", finish: make(chan struct{}), subs: map[int]func(map[string]any){}, frames: sdk.NewStreamFrames(nil), toolIndex: map[string]int{}, toolArgs: map[string]any{}}
	events := make(chan map[string]any, 3)
	s.OnEvent(func(event map[string]any) { events <- event })
	s.handleEvent(map[string]any{"type": "agent_end", "isTerminal": true})
	deadline := time.After(time.Second)
	for {
		select {
		case event := <-events:
			if event["type"] == "usage_updated" {
				usage := event["usage"].(*sdk.AgentUsage)
				if usage.InputTokens != 10 || usage.OutputTokens != 4 {
					t.Fatalf("usage=%+v", usage)
				}
				return
			}
		case <-deadline:
			t.Fatal("usage_updated not emitted")
		}
	}
}
