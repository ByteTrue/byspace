//go:build byspace_tts

package daemon

import _ "embed"

// sherpa-onnx-win-x64@1.12.28 from the PASEO 05ee512c lockfile.
//
//go:embed tts_bundle/sherpa-onnx-c-api.dll
var ttsAPI string

//go:embed tts_bundle/onnxruntime.dll
var ttsORT string

const ttsAPIHash = "a4da7e6cbc850296f46bd0a3ca68cc3cfd1d87f135aefb29bee19a50f18ba128"
const ttsORTHash = "102e19d55820d7609bb6deb67074a0a6cbfabb6be474b9b3013022b1459b71c7"
