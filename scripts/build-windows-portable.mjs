// Run from the repository root after exporting both clients.

import { collectNotices, stagePortable } from "./windows-notices.mjs";
import { speechOverlay } from "./check-tts-windows.mjs";
import { execFileSync } from "node:child_process";
import {
  constants,
  copyFileSync,
  mkdirSync,
  unlinkSync,
  mkdtempSync,
  readFileSync,
  writeFileSync,
} from "node:fs";
import { join, resolve } from "node:path";

if (process.platform !== "win32" || process.arch !== "x64") {
  throw new Error("Requires Windows x64.");
}
const target = JSON.parse(
  execFileSync("go", ["env", "-json", "GOOS", "GOARCH"], { encoding: "utf8" }),
);
if (target.GOOS !== "windows" || target.GOARCH !== "amd64") {
  throw new Error("Cross compilation is not supported.");
}
const run = (tool, args) => execFileSync(tool, args, { stdio: "inherit" });
run(process.execPath, ["scripts/check-exports.mjs", "web", "desktop"]);
const { version } = JSON.parse(readFileSync("package.json", "utf8"));
const match = /^(\d+)\.(\d+)\.(\d+)(?:-[0-9A-Za-z.-]+)?$/.exec(version);
if (
  !match ||
  match.slice(1).some((part) => Number(part) > 65535) ||
  !readFileSync("internal/daemon/session.go", "utf8").includes(`const Version = "${version}"`)
) {
  throw new Error("Check package and daemon versions before packaging.");
}
const numeric = [...match.slice(1).map(Number), 0].join(",");
mkdirSync("build", { recursive: true });
const dir = mkdtempSync(resolve("build", "portable-"));
const overlay = join(dir, "speech.json");
writeFileSync(
  overlay,
  JSON.stringify(speechOverlay(new URL("../node_modules/sherpa-onnx-win-x64/", import.meta.url))),
);
const flags = ["-tags", "desktop,production,byspace_tts", "-overlay", overlay];
const notices = collectNotices(dir);
const rc = join(dir, "byspace.rc");
const res = join(dir, "byspace.res");
const obj = join(dir, "byspace.syso");

writeFileSync(
  rc,
  `1 ICON "assets/brand/desktop/icon.ico"
1 VERSIONINFO
FILEVERSION ${numeric}
PRODUCTVERSION ${numeric}
FILEOS 0x40004
FILETYPE 1
BEGIN
  BLOCK "StringFileInfo"
  BEGIN
    BLOCK "040904B0"
    BEGIN
      VALUE "FileDescription", "BySpace"
      VALUE "FileVersion", "${version}"
      VALUE "OriginalFilename", "byspace.exe"
      VALUE "ProductName", "BySpace"
      VALUE "ProductVersion", "${version}"
    END
  END
  BLOCK "VarFileInfo"
  BEGIN
    VALUE "Translation", 0x0409, 1200
  END
END
`,
);
run("rc.exe", ["/nologo", "/fo", res, rc]);
run("cvtres.exe", ["/nologo", "/machine:x64", "/out:" + obj, res]);
// Go loadpe rejects MSVC's absolute @comp.id symbol in resource-only COFF.
// Leave symbol indices intact and omit only that compiler stamp's name.
const coff = readFileSync(obj);
const first = coff.readUInt32LE(8);
if (
  coff.subarray(first, first + 8).toString() === "@comp.id" &&
  coff.readInt16LE(first + 12) === -1 &&
  coff.readUInt8(first + 17) === 0
) {
  coff.fill(0, first, first + 8);
  writeFileSync(obj, coff);
}
const resource = resolve("cmd/byspace/portable_windows_amd64.syso");
const exe = join(dir, "byspace.exe");
// Refuse a stale object or a second packaging build.
copyFileSync(obj, resource, constants.COPYFILE_EXCL);
try {
  run("go", ["build", ...flags, "-trimpath", "-o", exe, "./cmd/byspace"]);
} finally {
  unlinkSync(resource);
}
console.log(stagePortable(dir, exe, version, notices, flags));
