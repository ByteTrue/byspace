package providers

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Count real filesystem calls, including calls made through an opened handle.
// The optional gate runs after metadata has been captured, not after a sleep.
type agyMeasuredFiles struct {
	mu        sync.Mutex
	counts    agyFileCounts
	afterStat func()
	statOnce  sync.Once
	readOnce  sync.Once
	statError error
	readError error
}

type agyFileCounts struct {
	Resolve, Open, Stat, Read, Close int
}

func (f *agyMeasuredFiles) snapshot() agyFileCounts {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.counts
}
func (f *agyMeasuredFiles) EvalSymlinks(path string) (string, error) {
	f.mu.Lock()
	f.counts.Resolve++
	f.mu.Unlock()
	return filepath.EvalSymlinks(path)
}
func (f *agyMeasuredFiles) Open(path string) (agyTranscriptFile, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.counts.Open++
	f.mu.Unlock()
	return &agyMeasuredFile{File: file, files: f}, nil
}

type agyMeasuredFile struct {
	*os.File
	files *agyMeasuredFiles
}

func (f *agyMeasuredFile) Stat() (os.FileInfo, error) {
	f.files.mu.Lock()
	f.files.counts.Stat++
	f.files.mu.Unlock()
	info, err := f.File.Stat()
	if f.files.statError != nil {
		var injected error
		f.files.statOnce.Do(func() { injected = f.files.statError })
		if injected != nil {
			return nil, injected
		}
	}
	if f.files.afterStat != nil {
		f.files.statOnce.Do(f.files.afterStat)
	}
	return info, err
}
func (f *agyMeasuredFile) ReadAt(p []byte, off int64) (int, error) {
	f.files.mu.Lock()
	f.files.counts.Read++
	f.files.mu.Unlock()
	n, err := f.File.ReadAt(p, off)
	if err == nil && f.files.readError != nil {
		f.files.readOnce.Do(func() { err = f.files.readError })
	}
	return n, err
}
func (f *agyMeasuredFile) Close() error {
	f.files.mu.Lock()
	f.files.counts.Close++
	f.files.mu.Unlock()
	return f.File.Close()
}

func agyMeasureSessionFiles(t *testing.T, s *ACPSession) {
	t.Helper()
	files := &agyMeasuredFiles{}
	s.mu.Lock()
	s.agy.root.reader.files = files
	s.mu.Unlock()
	t.Cleanup(func() {
		if err := s.CloseAndWait(); err != nil {
			t.Error(err)
		}
		counts := files.snapshot()
		t.Logf("native session filesystem calls=%+v", counts)
		if counts.Open != counts.Close {
			t.Errorf("native session leaked transcript handles: %+v", counts)
		}
	})
}

func agyReadTexts(r *agyTranscript) []string {
	var texts []string
	r.scan(func(step agyTranscriptStep) { texts = append(texts, step.Content) })
	return texts
}

func TestAGYTranscriptSnapshotUsesOneConfinedHandle(t *testing.T) {
	for _, count := range []int{0, 1, 9} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			dir := t.TempDir()
			var steps []map[string]any
			payload := strings.Repeat("x", 1_000_000)
			for range count {
				steps = append(steps, agyReply(payload))
			}
			agyWriteSteps(t, dir, "child", false, steps...)
			files := &agyMeasuredFiles{}
			r := agyTranscript{base: dir, id: "child", path: agyTranscriptPath(dir, "child"), files: files}
			texts := agyReadTexts(&r)
			if len(texts) != count {
				t.Fatalf("snapshot rows = %d, want %d", len(texts), count)
			}
			for _, text := range texts {
				if text != payload {
					t.Fatal("snapshot lost or mixed a large row")
				}
			}
			counts := files.snapshot()
			t.Logf("fixed snapshot rows=%d filesystem calls=%+v", count, counts)
			if counts.Resolve != 2 || counts.Open != 1 || counts.Stat != 1 || counts.Close != 1 {
				t.Fatalf("one confined snapshot must use one validated handle: %+v", counts)
			}
			before := counts
			if texts := agyReadTexts(&r); len(texts) != 0 {
				t.Fatalf("unchanged transcript replayed %d rows", len(texts))
			}
			after := files.snapshot()
			if after.Open-before.Open != 1 || after.Stat-before.Stat != 1 || after.Close-before.Close != 1 || after.Read != before.Read {
				t.Fatalf("empty refresh performed duplicate I/O: before=%+v after=%+v", before, after)
			}
		})
	}
}

func TestAGYTranscriptSnapshotDefersAppendUntilRefresh(t *testing.T) {
	dir := t.TempDir()
	agyWriteSteps(t, dir, "child", false, agyReply("before snapshot"))
	files := &agyMeasuredFiles{afterStat: func() {
		agyWriteSteps(t, dir, "child", true, agyReply("after snapshot"))
	}}
	r := agyTranscript{base: dir, id: "child", path: agyTranscriptPath(dir, "child"), files: files}
	if got := agyReadTexts(&r); !reflect.DeepEqual(got, []string{"before snapshot"}) {
		t.Fatalf("snapshot chased an append: %q", got)
	}
	if got := agyReadTexts(&r); !reflect.DeepEqual(got, []string{"after snapshot"}) {
		t.Fatalf("refresh lost the deferred append: %q", got)
	}
}

func TestAGYTranscriptRefreshesReplacementAndTruncation(t *testing.T) {
	dir := t.TempDir()
	path := agyTranscriptPath(dir, "child")
	agyWriteSteps(t, dir, "child", false, agyReply("first"))
	r := agyTranscript{base: dir, id: "child", path: path}
	if got := agyReadTexts(&r); !reflect.DeepEqual(got, []string{"first"}) {
		t.Fatalf("initial rows = %q", got)
	}
	// The replacement is larger than the old offset, so size alone cannot detect it.
	agyWriteSteps(t, dir, "replacement", false, agyReply("replacement is larger than the old file"))
	if err := os.Rename(agyTranscriptPath(dir, "replacement"), path); err != nil {
		t.Fatal(err)
	}
	if got := agyReadTexts(&r); !reflect.DeepEqual(got, []string{"replacement is larger than the old file"}) {
		t.Fatalf("replacement rows = %q", got)
	}
	agyWriteSteps(t, dir, "child", false, agyReply("short"))
	if got := agyReadTexts(&r); !reflect.DeepEqual(got, []string{"short"}) {
		t.Fatalf("truncated rows = %q", got)
	}
}

func TestAGYTranscriptRejectsEscapedAndNonRegularFiles(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	agyWriteSteps(t, outside, "child", false, agyReply("outside"))
	files := &agyMeasuredFiles{}
	r := agyTranscript{base: dir, id: "child", path: agyTranscriptPath(outside, "child"), files: files}
	if rows := agyReadTexts(&r); len(rows) != 0 || files.snapshot().Open != 0 {
		t.Fatal("opened a transcript outside its native conversation")
	}
	path := agyTranscriptPath(dir, "child")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	r.path = path
	if rows := agyReadTexts(&r); len(rows) != 0 {
		t.Fatal("read a non-regular transcript")
	}
	counts := files.snapshot()
	if counts.Open != counts.Close {
		t.Fatalf("non-regular file leaked a handle: %+v", counts)
	}
}

type agyRedirectedFiles struct {
	*agyMeasuredFiles
	from, to string
	redirect bool
}

func (f *agyRedirectedFiles) EvalSymlinks(path string) (string, error) {
	if f.redirect && path == f.from {
		path = f.to
	}
	return f.agyMeasuredFiles.EvalSymlinks(path)
}

func TestAGYTranscriptRevalidatesResolvedPathOnRefresh(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	agyWriteSteps(t, dir, "child", false, agyReply("owned"))
	agyWriteSteps(t, outside, "child", false, agyReply("outside"))
	path := agyTranscriptPath(dir, "child")
	// Inject the result of a changed symlink at the filesystem boundary;
	// creating real symlinks requires unavailable privileges on some Windows hosts.
	files := &agyRedirectedFiles{agyMeasuredFiles: &agyMeasuredFiles{}, from: path, to: agyTranscriptPath(outside, "child")}
	r := agyTranscript{base: dir, id: "child", path: path, files: files}
	if got := agyReadTexts(&r); !reflect.DeepEqual(got, []string{"owned"}) {
		t.Fatalf("initial transcript = %q", got)
	}
	files.redirect = true
	before := files.snapshot()
	if got := agyReadTexts(&r); len(got) != 0 {
		t.Fatalf("refresh followed an escaping resolved path: %q", got)
	}
	if after := files.snapshot(); after.Open != before.Open {
		t.Fatalf("opened an escaping resolved path: before=%+v after=%+v", before, after)
	}
}

func TestAGYTranscriptPreservesPartialLinesAndReadErrors(t *testing.T) {
	dir := t.TempDir()
	path := agyTranscriptPath(dir, "child")
	agyWriteSteps(t, dir, "child", false)
	if err := os.WriteFile(path, []byte(`{"type":"PLANNER_RESPONSE","content":"par`), 0600); err != nil {
		t.Fatal(err)
	}
	r := agyTranscript{base: dir, id: "child", path: path}
	if rows := agyReadTexts(&r); len(rows) != 0 {
		t.Fatalf("published an incomplete line: %q", rows)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.WriteString("tial\"}\n")
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		t.Fatalf("append partial line: %v, %v", writeErr, closeErr)
	}
	if rows := agyReadTexts(&r); !reflect.DeepEqual(rows, []string{"partial"}) {
		t.Fatalf("lost a partial line across refresh: %q", rows)
	}

	large := strings.Repeat("x", 2*agyReadChunk)
	agyWriteSteps(t, dir, "child", true, agyReply("before read error"), agyReply(large))
	files := &agyMeasuredFiles{readError: io.ErrUnexpectedEOF}
	r.files = files
	if rows := agyReadTexts(&r); len(rows) != 1 || rows[0] != "before read error" {
		t.Fatalf("rows before the read error = %d, want one complete row", len(rows))
	}
	if rows := agyReadTexts(&r); len(rows) != 1 || rows[0] != large {
		t.Fatal("lost or duplicated the partial row after the read error")
	}
	counts := files.snapshot()
	if counts.Open != counts.Close {
		t.Fatalf("read error leaked a handle: %+v", counts)
	}
}

func TestAGYTranscriptRecoversAfterStatErrorAndOversizedLine(t *testing.T) {
	dir := t.TempDir()
	agyWriteSteps(t, dir, "child", false, agyReply(strings.Repeat("x", agyMaxLine+1)), agyReply("after oversized line"))
	files := &agyMeasuredFiles{statError: io.ErrClosedPipe}
	r := agyTranscript{base: dir, id: "child", path: agyTranscriptPath(dir, "child"), files: files}
	if rows := agyReadTexts(&r); len(rows) != 0 {
		t.Fatal("published a row without valid file metadata")
	}
	if counts := files.snapshot(); counts.Open != counts.Close {
		t.Fatalf("stat error leaked a handle: %+v", counts)
	}
	if rows := agyReadTexts(&r); !reflect.DeepEqual(rows, []string{"after oversized line"}) {
		t.Fatal("oversized line prevented a later valid row from being read")
	}
	if counts := files.snapshot(); counts.Open != counts.Close {
		t.Fatalf("oversized line leaked a handle: %+v", counts)
	}
}
