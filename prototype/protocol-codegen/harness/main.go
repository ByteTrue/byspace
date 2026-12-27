// Throwaway Go harness for issue #403 (H2): checks that generated DTOs compile, decode the
// contract corpus, and re-marshal without losing the structural shape.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	protocoldto "github.com/ByteTrue/byspace/prototype/protocol-codegen/generated"
)

type corpusCase struct {
	ID    string          `json:"id"`
	Kind  string          `json:"kind"`
	Input json.RawMessage `json:"input"`
}

type corpusMessage struct {
	Cases []corpusCase `json:"cases"`
}

type corpus struct {
	Messages map[string]corpusMessage `json:"messages"`
}

type caseResult struct {
	ID      string          `json:"id"`
	Decoded bool            `json:"decoded"`
	Output  json.RawMessage `json:"output,omitempty"`
	Error   string          `json:"error,omitempty"`
}

type messageResult struct {
	Message string       `json:"message"`
	Results []caseResult `json:"results"`
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./prototype/protocol-codegen/harness <cases.json>")
		os.Exit(2)
	}
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		panic(err)
	}
	var input corpus
	if err := json.Unmarshal(raw, &input); err != nil {
		panic(err)
	}
	order := []string{"server_info", "workspace.worktree.create.request", "providers_snapshot_update"}
	var report []messageResult
	for _, message := range order {
		cfg, ok := input.Messages[message]
		if !ok {
			continue
		}
		results := make([]caseResult, 0, len(cfg.Cases))
		for _, c := range cfg.Cases {
			var decoded any
			switch message {
			case "server_info":
				var dto protocoldto.ServerInfoPayload
				decoded = &dto
			case "workspace.worktree.create.request":
				var dto protocoldto.CreateBySpaceWorktreeRequest
				decoded = &dto
			case "providers_snapshot_update":
				var dto protocoldto.ProvidersSnapshotUpdate
				decoded = &dto
			}
			result := caseResult{ID: c.ID}
			if err := json.Unmarshal(c.Input, decoded); err != nil {
				result.Error = err.Error()
			} else {
				result.Decoded = true
				switch dto := decoded.(type) {
				case *protocoldto.ServerInfoPayload:
					result.Output, err = json.Marshal(dto)
				case *protocoldto.CreateBySpaceWorktreeRequest:
					result.Output, err = json.Marshal(dto)
				case *protocoldto.ProvidersSnapshotUpdate:
					result.Output, err = json.Marshal(dto)
				}
				if err != nil {
					result.Decoded = false
					result.Output = nil
					result.Error = err.Error()
				}
			}
			results = append(results, result)
		}
		report = append(report, messageResult{Message: message, Results: results})
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(map[string]any{"messages": report}); err != nil {
		panic(err)
	}
}
