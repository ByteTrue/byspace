//go:build byspace_tts

package daemon

import _ "embed"

// sherpa-onnx-linux-x64@1.12.28, commit 86d3d00e, ONNX Runtime 1.23.2.
//
//go:embed tts_bundle/libsherpa-onnx-c-api.so
var ttsAPI string

//go:embed tts_bundle/libonnxruntime.so
var ttsORT string

const ttsAPIHash = "a1675fd6d4cb726db0bbed629325c1f871387ddcdba668529601ea1af02e300e"
const ttsORTHash = "7a6019216c8b6194101291ab8cd1ad9803f087306b10f6f0ef384c52fe879138"
