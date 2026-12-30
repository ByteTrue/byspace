//go:build !byspace_tts

package daemon

// Headless and developer builds have no runtime assets by default. Distribution
// preparation copies only the two files from the lockfile-pinned local package.
// Run go generate ./internal/daemon then go build -tags byspace_tts ./cmd/byspace.
//
//go:generate cp ../../node_modules/sherpa-onnx-linux-x64/libonnxruntime.so ../../node_modules/sherpa-onnx-linux-x64/libsherpa-onnx-c-api.so ./tts_bundle/
