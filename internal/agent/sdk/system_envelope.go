package sdk

import (
	"regexp"
	"strings"
)

// System envelope markers, ported from agent-prompt.ts.
//
// BySpace injects prompts on its own behalf — a chat mention, a schedule firing, a
// notify-on-finish ping. Those arrive as user messages at the provider, but they are not
// something the human said, and showing them as a user bubble makes the transcript lie about
// who asked for what. Wrapping them in a tagged envelope lets the daemon strip them from the
// timeline while the provider still receives plain text.
const (
	SystemEnvelopeOpen  = "<byspace-system>"
	SystemEnvelopeClose = "</byspace-system>"
)

var systemEnvelopePattern = regexp.MustCompile(`(?s)^<byspace-system>\n.*\n</byspace-system>$`)

// FormatSystemNotificationPrompt wraps a body so the receiving agent recognises it as
// system-injected context rather than a user turn.
func FormatSystemNotificationPrompt(reason string) string {
	return SystemEnvelopeOpen + "\n" + reason + "\n" + SystemEnvelopeClose
}

// IsSystemInjectedEnvelope reports whether a message body is a system envelope.
//
// The match is anchored and requires the exact newline layout FormatSystemNotificationPrompt
// produces, so a user who types the tag by hand is not silently hidden from their own
// transcript.
func IsSystemInjectedEnvelope(text string) bool {
	return systemEnvelopePattern.MatchString(text)
}

func StripSystemInjectedEnvelopeSuffix(text string) (string, bool) {
	if IsSystemInjectedEnvelope(text) {
		return "", true
	}
	visible, suffix := SplitCheckpointSuffix(text)
	if suffix == "" {
		return text, false
	}
	if IsSystemInjectedEnvelope(visible) {
		return "", true
	}
	return visible, true
}

// SplitCheckpointSuffix separates the archived context from the user input so
// attachment hints can stay with the input and the envelope stays last.
func SplitCheckpointSuffix(text string) (string, string) {
	loc := systemEnvelopeSuffixPattern.FindStringIndex(text)
	if loc == nil {
		return text, ""
	}
	return text[:loc[0]], text[loc[0]:]
}

var systemEnvelopeSuffixPattern = regexp.MustCompile(`(?s)\n\n<byspace-system>\n\[BySpace archived Chief checkpoint context\..*\n</byspace-system>$`)

// Review prompts and their draft answers stay in native history. The daemon
// publishes the accepted answer separately after checking for newer input.
const ReviewEnvelopePrefix = SystemEnvelopeOpen + "\n[Internal review]\n"

func FormatReviewPrompt(body string) string {
	return FormatSystemNotificationPrompt("[Internal review]\n" + body)
}

func IsReviewPrompt(text string) bool {
	return strings.HasPrefix(text, ReviewEnvelopePrefix) && IsSystemInjectedEnvelope(text)
}
