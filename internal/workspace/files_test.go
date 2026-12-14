package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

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
