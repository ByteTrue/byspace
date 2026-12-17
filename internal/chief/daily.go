package chief

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func syncDailyDecisions(workspaceDir string, since int) error {
	journalMu.Lock()
	defer journalMu.Unlock()
	entries, err := readJournalLocked(workspaceDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Cursor <= since {
			continue
		}
		if err := recordDailyDecisions(workspaceDir, entry); err != nil {
			return fmt.Errorf("chief: daily decisions for checkpoint %d: %w", entry.Cursor, err)
		}
	}
	return nil
}

// Daily notes are a readable selection of checkpoint facts. The cursor identifies one
// addition even if the user edits its text or two archives share the same minute.
// The caller holds journalMu.
func recordDailyDecisions(workspaceDir string, entry JournalEntry) error {
	var decisions strings.Builder
	for line := range strings.SplitSeq(entry.Content, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		mark, _, _ := strings.Cut(line, " ")
		switch mark {
		case "[decision]", "[exception]", "[correction]", "[permanent]":
			decisions.WriteString("- " + line + "\n")
		}
	}
	if decisions.Len() == 0 {
		return nil
	}
	at, err := time.Parse(journalTimestampLayout, entry.Timestamp)
	if err != nil {
		return err
	}
	day := at.Format(time.DateOnly)
	path := filepath.Join(ExpandPath(workspaceDir), "memory", "daily", day+".md")
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	marker := fmt.Sprintf("<!-- checkpoint %d -->", entry.Cursor)
	if bytes.Contains(data, []byte(marker)) {
		return nil
	}
	if len(data) == 0 {
		data = []byte("# " + day + "\n")
	}
	data = fmt.Appendf(data, "\n## %s %s\n\n%s", at.Format("15:04"), marker, decisions.String())
	return AtomicWriteFile(path, data, 0o600)
}
