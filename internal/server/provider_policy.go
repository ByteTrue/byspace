package server

import "github.com/ByteTrue/byspace/internal/store"

// recordIsPiBacked reports whether the record's provider is Pi, the provider that keeps its
// transcript in a session file a read can parse.
func recordIsPiBacked(rec store.AgentRecord) bool {
	return rec.Provider == "" || rec.Provider == "pi"
}
