//go:build windows

package tray

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/selfupdate"
)

func TestAskInstallFolderSkipsOnCI(t *testing.T) {
	t.Setenv("CI", "true")
	if prompt := AskInstallFolder(); prompt != nil {
		t.Fatal("AskInstallFolder must return nil when CI=true")
	}
}

func TestInstallDialogLoopValidationAndCancel(t *testing.T) {
	root := t.TempDir()
	downloads := filepath.Join(root, "Downloads")
	tools := filepath.Join(root, "Tools")
	wantDir := filepath.Join(tools, "BySpace")

	var notes []string
	var pickedQueue = []string{downloads, tools}
	step := 0
	driver := installDialogDriver{
		showTaskDialog: func(_ installWords, dir, note, _ string) (int, error) {
			notes = append(notes, note)
			step++
			switch step {
			case 1:
				return idInstall, nil // default dir is downloads -> refused
			case 2:
				return idChange, nil // picks downloads -> refused directly before appending \BySpace
			case 3:
				return idChange, nil // picks tools -> becomes tools\BySpace
			default:
				if !strings.EqualFold(dir, wantDir) {
					t.Fatalf("dir after Change = %q, want %q", dir, wantDir)
				}
				return idInstall, nil
			}
		},
		pickFolder: func(_, _ string) (string, error) {
			picked := pickedQueue[0]
			pickedQueue = pickedQueue[1:]
			return picked, nil
		},
	}

	got := installDialog(installWordsFor("en"), downloads, "", func(dir string) error {
		if strings.EqualFold(dir, downloads) {
			return selfupdate.ErrDownloadFolder
		}
		return nil
	}, driver)
	if !strings.EqualFold(got, wantDir) {
		t.Fatalf("installDialog = %q, want %q", got, wantDir)
	}
	if len(notes) != 4 || !strings.Contains(notes[1], downloads) || !strings.Contains(notes[2], downloads) {
		t.Fatalf("expected download refusal notes on initial install and Change->Downloads, got %v", notes)
	}

	cancelDriver := installDialogDriver{
		showTaskDialog: func(_ installWords, _, _, _ string) (int, error) {
			return 2 /* IDCANCEL */, nil
		},
	}
	if cancelled := installDialog(installWordsFor("en"), wantDir, "", func(string) error { return nil }, cancelDriver); cancelled != "" {
		t.Fatalf("cancelled dialog = %q, want empty", cancelled)
	}
}
