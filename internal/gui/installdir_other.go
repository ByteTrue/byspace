//go:build !windows

package gui

func askInstallFolder() func(suggest string, check func(string) error) string { return nil }
