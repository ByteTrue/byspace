package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadFileIfImageChanged(t *testing.T) {
	root := t.TempDir()
	image := filepath.Join(root, "preview.png")
	if err := os.WriteFile(image, []byte("png"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(image)
	if err != nil {
		t.Fatal(err)
	}
	cold, err := ReadFileIfImageChanged(root, "preview.png", 3, "")
	if err != nil || cold.Content != "cG5n" || cold.ImageDigest == "" {
		t.Fatalf("cold: %+v, %v", cold, err)
	}
	warm, err := ReadFileIfImageChanged(filepath.ToSlash(root), filepath.ToSlash(image), 3, cold.ImageDigest)
	if err != nil || warm.Content != "" || warm.Encoding != "none" || warm.ImageDigest != cold.ImageDigest {
		t.Fatalf("warm: %+v, %v", warm, err)
	}
	if _, err := ReadFileIfImageChanged(root, image, 2, cold.ImageDigest); err != ErrFileTooLarge {
		t.Fatalf("limit: %v", err)
	}
	if _, err := ReadFileIfImageChanged(t.TempDir(), image, 3, cold.ImageDigest); err == nil || err.Error() != AccessOutsideWorkspaceErr {
		t.Fatalf("scope: %v", err)
	}
	if err := os.WriteFile(image, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(image, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	fresh, err := ReadFileIfImageChanged(root, image, 3, cold.ImageDigest)
	if err != nil || fresh.Content != "bmV3" || fresh.ImageDigest == cold.ImageDigest {
		t.Fatalf("rewritten: %+v, %v", fresh, err)
	}
	if err := os.Remove(image); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFileIfImageChanged(root, image, 3, cold.ImageDigest); !os.IsNotExist(err) {
		t.Fatalf("deleted: %v", err)
	}
}

func TestReadFileAbsoluteImagePreview(t *testing.T) {
	root := t.TempDir()
	image := filepath.Join(root, "preview.png")
	if err := os.WriteFile(image, []byte("png"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFileWithLimit(root, image, 2); err != ErrFileTooLarge {
		t.Fatalf("preview limit: %v", err)
	}
	if _, err := ReadFile(t.TempDir(), image); err == nil || err.Error() != AccessOutsideWorkspaceErr {
		t.Fatalf("out-of-scope preview: %v", err)
	}
	if file, err := ReadFileWithLimit(root, "preview.png", 3); err != nil || file.Path != "preview.png" {
		t.Fatalf("relative preview: %+v, %v", file, err)
	}
	for _, cwd := range []string{filepath.VolumeName(image) + string(filepath.Separator), root} {
		file, err := ReadFile(filepath.ToSlash(cwd), filepath.ToSlash(image))
		if err != nil {
			t.Errorf("preview from %q: %v", cwd, err)
			continue
		}
		if file.Kind != "image" || file.Content != "cG5n" {
			t.Errorf("unexpected preview: %+v", file)
		}
	}
}

func TestReadFileCompleteText(t *testing.T) {
	root := t.TempDir()
	prefix := "\ufeff" + strings.Repeat("a", 8188)
	for _, tc := range []struct{ suffix, kind string }{
		{"雪\r\n", "text"}, {"aa\xff", "binary"}, {"aa\x00", "binary"}, {strings.Repeat("\x01", 4000), "binary"},
	} {
		data := prefix + tc.suffix
		if err := os.WriteFile(filepath.Join(root, "test.txt"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		file, err := ReadFileWithLimit(root, "test.txt", len(data))
		if err != nil || file.Kind != tc.kind || file.Size != int64(len(data)) || (tc.kind == "text" && file.Content != data) || (tc.kind == "binary" && file.Content != "") || file.Revision != StatFileVersion(root, "test.txt").Revision {
			t.Errorf("want %s for %d bytes, got %v, %v", tc.kind, len(data), file, err)
		}
		if _, err := ReadFileWithLimit(root, "test.txt", len(data)-1); err != ErrFileTooLarge {
			t.Errorf("limit: %v", err)
		}
	}
}
