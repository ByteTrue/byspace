//go:build !windows

package providers

func ompTransientResponseReadError(_ error) bool {
	return false
}
