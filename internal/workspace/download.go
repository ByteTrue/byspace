package workspace

import (
	"errors"
	"os"
	"path/filepath"
)

// DownloadTarget retains metadata only. A later open must match both the
// directory and the selected entry, including its resolved link destination.
type DownloadTarget struct {
	root, entry, file os.FileInfo
	target            string
}

func StatDownload(cwd, name string) (DownloadTarget, error) {
	if !filepath.IsAbs(cwd) {
		return DownloadTarget{}, errors.New(AccessOutsideWorkspaceErr)
	}
	p, err := resolveScopedPath(cwd, name)
	if err != nil {
		return DownloadTarget{}, err
	}
	defer p.root.Close()
	return p.downloadTarget()
}

func (p scopedPath) downloadTarget() (DownloadTarget, error) {
	root, err := p.root.Stat(".")
	if err != nil {
		return DownloadTarget{}, err
	}
	entry, err := p.root.Lstat(p.entry)
	if err != nil {
		return DownloadTarget{}, err
	}
	file, err := p.root.Stat(p.target)
	if err != nil {
		return DownloadTarget{}, err
	}
	if !file.Mode().IsRegular() {
		return DownloadTarget{}, errors.New("not a regular file")
	}
	return DownloadTarget{root, entry, file, p.target}, nil
}

func (d DownloadTarget) Size() int64 { return d.file.Size() }

func (d DownloadTarget) matches(info os.FileInfo) bool {
	return info.Mode().IsRegular() && os.SameFile(d.file, info) && d.Size() == info.Size() && d.file.ModTime().Equal(info.ModTime())
}

// Open returns the checked handle. The caller closes it after delivery.
func (d DownloadTarget) Open(cwd, name string) (*os.File, error) {
	p, err := resolveScopedPath(cwd, name)
	if err != nil {
		return nil, err
	}
	defer p.root.Close()
	now, err := p.downloadTarget()
	if err != nil {
		return nil, err
	}
	if d.target != now.target || !os.SameFile(d.root, now.root) || !os.SameFile(d.entry, now.entry) || !d.matches(now.file) {
		return nil, errors.New("download target changed")
	}
	f, err := p.root.Open(p.target)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !d.matches(info) {
		f.Close()
		return nil, errors.New("download target changed")
	}
	return f, nil
}
