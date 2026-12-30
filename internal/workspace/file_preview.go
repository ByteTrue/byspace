package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxPreviewBytes = 50 << 20
const previewBlock = 64 << 10

var errPreviewChanged = errors.New("File changed during read. Retry to load the latest version.")

// PreviewStamp follows the same rooted resolution as the reader, including absolute preview paths.
func PreviewStamp(root, path string) os.FileInfo {
	p, err := resolvePreview(root, path)
	if err != nil {
		return nil
	}
	defer p.root.Close()
	info, _ := p.root.Stat(p.target)
	return info
}

func SamePreviewStamp(a, b os.FileInfo) bool {
	return a != nil && b != nil && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && a.Mode() == b.Mode() && os.SameFile(a, b)
}

func PreviewVersion(root, path string) FileVersion {
	p, err := resolvePreview(root, path)
	if err != nil {
		return FileVersion{Status: "error", Cwd: root, Path: path, Error: err.Error()}
	}
	defer p.root.Close()
	v, _ := p.version(root, forPreview)
	v.Path = path
	return v
}

// PreviewStream borrows each block until Chunk returns. The caller commits
// the transfer only on a successful return with nil inline content.
type PreviewStream interface {
	Begin(FileContent) error
	Chunk([]byte) error
}

func ReadPreview(ctx context.Context, root, path string, limit int, digest string, stream PreviewStream) (*FileContent, error) {
	if limit <= 0 || limit > MaxPreviewBytes {
		limit = MaxPreviewBytes
	}
	return readPreview(ctx, root, path, limit, digest, stream)
}

func readPreview(ctx context.Context, root, path string, limit int, digest string, stream PreviewStream) (*FileContent, error) {
	p, err := resolvePreview(root, path)
	if err != nil {
		return nil, err
	}
	defer p.root.Close()
	info, err := p.root.Stat(p.target)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("Requested path is not a file")
	}
	if limit > 0 && info.Size() > int64(limit) {
		return nil, ErrFileTooLarge
	}
	f, err := p.root.Open(p.target)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !SamePreviewStamp(info, opened) {
		return nil, errPreviewChanged
	}
	inline := stream == nil || info.Size() <= previewBlock
	var raw []byte
	if inline {
		raw = make([]byte, 0, info.Size())
	}
	var text textScan
	sum, err := scanPreview(ctx, f, info, func(b []byte) error {
		text.add(b)
		if inline {
			raw = append(raw, b...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !SamePreviewStamp(info, PreviewStamp(root, path)) {
		return nil, errPreviewChanged
	}
	fc := FileContent{Path: p.display, Size: info.Size(), ModifiedAt: info.ModTime().UTC().Format(time.RFC3339Nano), Revision: fileRevision(info, sum)}
	ext := strings.ToLower(filepath.Ext(p.display))
	if mime, ok := imageMimeByExt[ext]; ok {
		fc.Kind, fc.MimeType, fc.ImageDigest = "image", mime, hex.EncodeToString(sum)
		if fc.ImageDigest == digest {
			fc.Encoding = "none"
			return &fc, nil
		}
		fc.Encoding = "base64"
		if inline {
			fc.Content = base64.StdEncoding.EncodeToString(raw)
		}
	} else if text.invalid || len(text.tail) > 0 || text.controls*10 > info.Size()*3 {
		fc.Kind, fc.MimeType, fc.Encoding = "binary", "application/octet-stream", "none"
		return &fc, nil
	} else {
		fc.Kind, fc.MimeType, fc.Encoding = "text", "text/plain", "utf-8"
		if ext == ".json" {
			fc.MimeType = "application/json"
		}
		if inline {
			fc.Content = string(raw)
		}
	}
	if inline {
		return &fc, nil
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	if err = stream.Begin(fc); err != nil {
		return nil, err
	}
	actual, err := scanPreview(ctx, f, info, stream.Chunk)
	if err != nil {
		return nil, err
	}
	if fileRevision(info, actual) != fc.Revision || !SamePreviewStamp(info, PreviewStamp(root, path)) {
		return nil, errPreviewChanged
	}
	return nil, nil
}

// Bound both passes by the original size, including growth while blocked on the receiver.
func scanPreview(ctx context.Context, f *os.File, info os.FileInfo, consume func([]byte) error) ([]byte, error) {
	h := sha256.New()
	buf := make([]byte, previewBlock)
	for remaining := info.Size(); remaining > 0; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		current, err := f.Stat()
		if err != nil || !SamePreviewStamp(info, current) {
			return nil, errPreviewChanged
		}
		block := buf[:min(remaining, previewBlock)]
		if _, err = io.ReadFull(f, block); err != nil {
			return nil, errPreviewChanged
		}
		h.Write(block)
		if err = consume(block); err != nil {
			return nil, err
		}
		remaining -= int64(len(block))
	}
	if n, err := f.Read(buf[:1]); n != 0 || err != io.EOF {
		return nil, errPreviewChanged
	}
	return h.Sum(nil), ctx.Err()
}

type textScan struct {
	controls int64
	invalid  bool
	tail     []byte
}

func (s *textScan) add(b []byte) {
	if s.invalid {
		return
	}
	controls := countControls(b)
	if controls < 0 {
		s.invalid = true
		return
	}
	s.controls += int64(controls)
	if len(s.tail) > 0 {
		for len(b) > 0 && !utf8.FullRune(s.tail) {
			s.tail = append(s.tail, b[0])
			b = b[1:]
		}
		if !utf8.FullRune(s.tail) {
			return
		}
		if !utf8.Valid(s.tail) {
			s.invalid = true
			return
		}
		s.tail = s.tail[:0]
	}
	// Only an incomplete final rune can straddle a block.
	i := len(b) - 1
	for i >= 0 && i >= len(b)-utf8.UTFMax && !utf8.RuneStart(b[i]) {
		i--
	}
	if i >= 0 && !utf8.FullRune(b[i:]) {
		s.tail = append(s.tail, b[i:]...)
		b = b[:i]
	}
	s.invalid = !utf8.Valid(b)
}
