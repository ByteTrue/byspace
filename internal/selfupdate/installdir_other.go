//go:build !windows

package selfupdate

// AskInstallFolder returns nil on the platforms that have nothing to settle: a Windows download
// is the only executable that has to be installed somewhere before it runs.
func AskInstallFolder() func(suggest string, check func(string) error) string { return nil }
