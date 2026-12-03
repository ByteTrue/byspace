//go:build windows

package gui

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/selfupdate"
)

func TestAskInstallFolderSkipsOnCI(t *testing.T) {
	was := selfupdate.AskFolder
	t.Cleanup(func() { selfupdate.AskFolder = was })

	selfupdate.AskFolder = func(string, func(string) error) string { return "" }
	t.Setenv("CI", "true")
	askInstallFolder()
	if selfupdate.AskFolder != nil {
		t.Fatal("askInstallFolder must clear AskFolder when CI=true")
	}
}

func TestInstallDialogLoopValidationAndCancel(t *testing.T) {
	origDialog := showInstallTaskDialog
	origPicker := pickInstallDir
	t.Cleanup(func() {
		showInstallTaskDialog = origDialog
		pickInstallDir = origPicker
	})

	root := t.TempDir()
	downloads := filepath.Join(root, "Downloads")
	picked := filepath.Join(root, "Tools")
	wantDir := filepath.Join(picked, "BySpace")

	var notes []string
	step := 0
	showInstallTaskDialog = func(_ installWords, dir, note, _ string) (int, error) {
		notes = append(notes, note)
		step++
		switch step {
		case 1:
			return idInstall, nil // hits ErrDownloadFolder on downloads
		case 2:
			return idChange, nil // picks Tools -> becomes Tools\BySpace
		default:
			if !strings.EqualFold(dir, wantDir) {
				t.Fatalf("dir after Change = %q, want %q", dir, wantDir)
			}
			return idInstall, nil
		}
	}
	pickInstallDir = func(_, _ string) (string, error) {
		return picked, nil
	}

	got := installDialog(installWordsFor("en"), downloads, "", func(dir string) error {
		if strings.EqualFold(dir, downloads) {
			return selfupdate.ErrDownloadFolder
		}
		return nil
	})
	if !strings.EqualFold(got, wantDir) {
		t.Fatalf("installDialog = %q, want %q", got, wantDir)
	}
	if len(notes) != 3 || !strings.Contains(notes[1], downloads) {
		t.Fatalf("expected download refusal note on retry, got %v", notes)
	}

	showInstallTaskDialog = func(_ installWords, _, _, _ string) (int, error) {
		return 2 /* IDCANCEL */, nil
	}
	if cancelled := installDialog(installWordsFor("en"), wantDir, "", func(string) error { return nil }); cancelled != "" {
		t.Fatalf("cancelled dialog = %q, want empty", cancelled)
	}
}
