//go:build !windows

package daemon

func bitmapIconPixels([]byte) []byte { return nil }
