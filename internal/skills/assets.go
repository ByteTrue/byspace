package skills

import (
	"embed"
	"io/fs"
)

//go:embed all:byspace*
var bundledFiles embed.FS

// BundledFS returns the shipped skill files, rooted at the bundle directory.
func BundledFS() fs.FS { return bundledFiles }
