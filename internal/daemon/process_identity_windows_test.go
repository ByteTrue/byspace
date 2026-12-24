//go:build windows

package daemon

// standInFileName is what an executable called name is called on this platform.
func standInFileName(name string) string {
	return name + ".exe"
}
