package naming

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// CommitMessagePrompt asks for a conventional commit subject.
//
// The diff is fed as context rather than asking the model to run git: it already has the diff,
// and a provider that runs a command to fetch it would need the same permissions the daemon has.
const CommitMessagePrompt = `Write a git commit message for the staged changes below.

Rules:
- One line, imperative mood, at most 72 characters ("add", not "added"/"adds").
- No trailing period. No quotes around it. No "commit message:" prefix.
- Say what changed and why it matters, not which files were touched.
- Reply with the message only.

Diff:
`

// PRTextPrompt asks for a pull request title and body.
const PRTextPrompt = `Write a pull request title and body for the changes below.

Rules:
- Title: one line, at most 72 characters, imperative mood.
- Body: 1-3 short paragraphs — what changed, why, and anything a reviewer must know.
- No headings, no bullet lists, no "Summary:" prefix.

Reply with JSON only, in exactly this shape:
{"title":"...","body":"..."}

Diff:
`

// PRText is a generated pull request title and body.
type PRText struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// CleanCommitMessage reduces a model reply to a usable git commit subject.
func CleanCommitMessage(reply string) string {
	return cleanCommitMessage(reply)
}

// ParsePRText extracts and validates a pull request title and body from a model reply.
func ParsePRText(reply string) (PRText, error) {
	jsonStart := strings.IndexByte(reply, '{')
	jsonEnd := strings.LastIndexByte(reply, '}')
	if jsonStart < 0 || jsonEnd <= jsonStart {
		return PRText{}, errors.New("model reply had no JSON object")
	}
	var text PRText
	if err := json.Unmarshal([]byte(reply[jsonStart:jsonEnd+1]), &text); err != nil {
		return PRText{}, fmt.Errorf("model reply was not the expected JSON: %w", err)
	}
	text.Title = strings.TrimSpace(text.Title)
	text.Body = strings.TrimSpace(text.Body)
	if text.Title == "" {
		return PRText{}, errors.New("model returned no title")
	}
	return text, nil
}
