//go:build !windows

package selfupdate

func installPath() string          { return "" }
func isDownloadFolder(string) bool { return false }
func exeVersion(string) uint64     { return 0 }
func readInstallDir() string       { return "" }
func writeInstallDir(string) error { return nil }
func readDeclined() string         { return "" }
func writeDeclined(string) error   { return nil }
