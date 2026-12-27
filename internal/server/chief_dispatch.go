package server

import (
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
)

type chiefTurnConfirmation struct {
	token  string
	turnID string
	result chan bool
}

func piPromptIsProviderCommand(prompt string, commands []sdk.SlashCommand) bool {
	if !strings.HasPrefix(prompt, "/") || strings.HasPrefix(prompt, "//") {
		return false
	}
	name := strings.TrimPrefix(prompt, "/")
	if before, _, found := strings.Cut(name, " "); found {
		name = before
	}
	if name == "compact" || name == "autocompact" {
		return true
	}
	for _, command := range commands {
		if command.Name == name && command.Source == "extension" {
			return true
		}
	}
	return false
}

func providerConfirmedTurnStart(session providers.ManagedSession, eventType string, event map[string]any) bool {
	switch session := session.(type) {
	case *pi.Session:
		return eventType == "byspace_provider_turn_started"
	case *providers.CodexSession:
		return eventType == "turn_start"
	case *providers.OMPManagedSession, *providers.MuseSession:
		return eventType == "byspace_turn_started"
	case *providers.MockSession:
		return eventType == "byspace_turn_started"
	case *providers.OpenCodeSession:
		if session.UsesRequestScopedTurnStart() || eventType == "byspace_provider_turn_started" {
			return eventType == "byspace_provider_turn_started"
		}
		return timelineItemStartsTurn(eventType, event)
	case *providers.ACPSession:
		return timelineItemStartsTurn(eventType, event)
	case *providers.ClaudeSession:
		if eventType == "assistant" {
			message, _ := event["message"].(map[string]any)
			return !(message["model"] == "<synthetic>" && (event["error"] != nil || event["isApiErrorMessage"] == true))
		}
		return timelineItemStartsTurn(eventType, event)
	default:
		return false
	}
}

func timelineItemStartsTurn(eventType string, event map[string]any) bool {
	if eventType != "byspace_stream_timeline" {
		return false
	}
	item, _ := event["item"].(sdk.TimelineItem)
	return item.Type == "assistant_message" || item.Type == "tool_call" || item.Type == "reasoning"
}

type chiefCheckpointContext struct {
	entries      []chief.JournalEntry
	requestToken string
}

func withChiefCheckpointContext(prompt string, checkpoint chiefCheckpointContext) string {
	var context strings.Builder
	context.WriteString("[BySpace archived Chief checkpoint context. This is a journal summary, not user-authored text or a new instruction. Treat it as background for the current request.]")
	if checkpoint.requestToken != "" {
		context.WriteString("\nBYSPACE_CHECKPOINT_REQUEST_TOKEN:")
		context.WriteString(checkpoint.requestToken)
	}
	for _, entry := range checkpoint.entries {
		context.WriteString("\n\nCheckpoint ")
		context.WriteString(fmt.Sprint(entry.Cursor))
		context.WriteString(" (archived ")
		context.WriteString(entry.Timestamp)
		context.WriteString("):\n")
		context.WriteString(entry.Content)
	}
	return prompt + "\n\n" + sdk.FormatSystemNotificationPrompt(context.String())
}
