//go:build (!linux && !windows) || !amd64 || android || !byspace_tts

package daemon

import "context"

func ttsReady() bool  { return false }
func ServeTTS() error { return offlineFailure }
func nativeSpeech(context.Context, string, result, string) ([]byte, error) {
	return nil, offlineFailure
}
