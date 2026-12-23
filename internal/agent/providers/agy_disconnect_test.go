package providers

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestAGYDisconnectSettlesChildBeforeExitAndReapsProcess(t *testing.T) {
	for _, subscription := range []string{"subscribed", "unsubscribe-on-child", "no-subscribers"} {
		t.Run(subscription, func(t *testing.T) {
			dir := t.TempDir()
			s := agyFixtureSession(t, dir, false)
			agyWriteSteps(t, dir, "root", false, agyPlanner(agyCall("invoke_subagent", nil)), agyCreated("worker"))
			agyWriteSteps(t, dir, "worker", false, agyPlanner(agyCall("read_file", nil)))
			agyPrompt(t, s, dir, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "spawn", "name": "invoke_subagent", "status": "completed"})
			child, ok := s.GetSubagent("parent", "worker")
			if !ok || child.Status != "running" {
				t.Fatalf("child before disconnect = %#v, found=%v", child, ok)
			}
			rows := agyChildTimeline(t, s, "worker")
			if len(rows) != 1 || rows[0].Item.Status != "running" {
				t.Fatalf("child tool before disconnect = %#v", rows)
			}

			events := make(chan string, 8)
			var unsubscribe func()
			unsubscribe = s.OnEvent(func(event map[string]any) {
				switch event["type"] {
				case "byspace_provider_subagents":
					d := event["subagent"].(sdk.SubagentDescriptor)
					// Reading session state from a subscriber must not deadlock on the close lock.
					child, found := s.GetSubagent("parent", d.ID)
					if !found || child.Status != "canceled" || s.Status() != "closed" {
						events <- "inconsistent-child-state"
					}
					if subscription == "unsubscribe-on-child" {
						unsubscribe()
					}
					events <- "child:" + d.Status
				case "process_exit":
					events <- "exit"
				}
			})
			if subscription == "no-subscribers" {
				unsubscribe()
			}
			err := agyPromptResult(t, s, dir, map[string]any{"fixtureDisconnect": true})
			if err == nil || !strings.Contains(err.Error(), "connection closed") || !strings.Contains(err.Error(), "fixture child transport disconnected") {
				t.Fatalf("disconnect lost recovery diagnostics: %v", err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if subscription != "no-subscribers" {
				var got []string
				for len(got) < 2 {
					select {
					case event := <-events:
						got = append(got, event)
					case <-ctx.Done():
						t.Fatalf("terminal delivery stalled: %v", got)
					}
				}
				if !reflect.DeepEqual(got, []string{"child:canceled", "exit"}) {
					t.Fatalf("disconnect event order = %v", got)
				}
			}
			// Do not call Close here: stdout disconnect must reclaim its process on its own.
			select {
			case <-s.waitDone:
			case <-ctx.Done():
				t.Fatal("disconnected owned process was not reaped")
			}
			exit, err := os.ReadFile(filepath.Join(dir, "exited"))
			if err != nil || string(exit) != "stdin closed" {
				t.Fatalf("fixture did not exit after stdin closure: %q, %v", exit, err)
			}
			child, ok = s.GetSubagent("parent", "worker")
			if !ok || child.Status != "canceled" {
				t.Fatalf("disconnected child = %#v, found=%v", child, ok)
			}
			rows = agyChildTimeline(t, s, "worker")
			if len(rows) != 1 || rows[0].Item.Status != "canceled" {
				t.Fatalf("disconnected child tool = %#v", rows)
			}
		})
	}
}
