// Build-time only. Runtime paths are never taken from settings or PATH.
import { createHash } from "node:crypto";
import { lstatSync, readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

if (process.platform !== "win32" || process.arch !== "x64") {
  throw new Error("This TTS build requires Windows x64.");
}
const bundle = new URL("../internal/daemon/tts_bundle/", import.meta.url);
export function speechOverlay(source = bundle) {
  const Replace = {};
  for (const [file, expected] of [
    ["sherpa-onnx-c-api.dll", "a4da7e6cbc850296f46bd0a3ca68cc3cfd1d87f135aefb29bee19a50f18ba128"],
    ["onnxruntime.dll", "102e19d55820d7609bb6deb67074a0a6cbfabb6be474b9b3013022b1459b71c7"],
  ]) {
    const url = new URL(file, source);
    const stat = lstatSync(url, { throwIfNoEntry: false });
    if (
      !stat?.isFile() ||
      stat.size > 16 << 20 ||
      createHash("sha256").update(readFileSync(url)).digest("hex") !== expected
    ) {
      throw new Error(
        `Missing or incompatible ${fileURLToPath(url)}. Use sherpa-onnx-win-x64@1.12.28.`,
      );
    }
    Replace[fileURLToPath(new URL(file, bundle))] = fileURLToPath(url);
  }
  return { Replace };
}
if (process.argv[1] === fileURLToPath(import.meta.url)) speechOverlay();
