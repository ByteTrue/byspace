# BySpace

[简体中文](README.zh-CN.md) · [日本語](README.ja.md) · [한국어](README.ko.md)

Use the Expo client to manage coding agents, workspaces and terminals on your own machine. One Go executable runs the CLI, Daemon and optional Relay. The desktop build adds Wails to that executable. The embedded Web client needs no separate server, Node or Bun at runtime. Individual agent tools may have their own requirements.

## Build from this checkout

Start in the repository root with Go 1.26 or newer and Node 24 with npm. Windows desktop uses the WebView2 Runtime. In PowerShell run:

```powershell
$env:LEFTHOOK = "0"
$env:ELECTRON_SKIP_BINARY_DOWNLOAD = "1"
$env:ONNXRUNTIME_NODE_INSTALL = "skip"
npm ci --no-audit --no-fund
npm run build:desktop
npm run dev:win:desktop
```

This exports the Web and desktop clients and builds `build/byspace.exe`. Wails connects through private local IPC. Quit the desktop app before switching to foreground Web development or rebuilding.

On Apple Silicon macOS install the Xcode command line tools. On Linux x86-64 install a C compiler and GTK 4, WebKitGTK 6 and XScreenSaver development files. For either desktop use the same npm steps with the variables exported in your shell and launch with `npm run dev:desktop`. For CLI and embedded Web only, use `npm run build:headless` after installing dependencies. Both builds write `build/byspace` (`build/byspace.exe` on Windows). With no arguments the headless build prints help and the desktop build opens Wails.

### Windows x64 local evaluation package

After exporting both clients, open an x64 Visual Studio Developer PowerShell with Windows SDK `rc.exe` and MSVC `cvtres.exe` on PATH. From the repository root run `npm run build:windows:portable`. This offline packaging step compares two traced Expo exports with the embedded assets and checks the EXE module list. Keep only the complete `build/portable-*/BySpace-windows-x64-local/` folder for local evaluation, including its licenses and manifest. See [portable checks and distribution limits](public-docs/installation.md). It embeds the desktop icon and the package version in Windows file properties. The regular development commands above do not add these resources.

Use native Windows amd64 Go defaults and run this build alone. It temporarily places `cmd/byspace/portable_windows_amd64.syso` in the main package. If interrupted, check for that generated file before any other build. This unsigned WebView2-dependent package embeds the two verified speech libraries from the locked Windows npm dependency. Keep optional dependencies enabled during `npm ci`. It provides no installer or upgrade validation. Historical Electron packaging instructions in docs/release.md and docs/testing.md do not apply to this Go build.

### Optional Windows x64 local speech build

After exporting both clients, stage only `onnxruntime.dll` and `sherpa-onnx-c-api.dll` from the verified `sherpa-onnx-win-x64@1.12.28` package in `internal/daemon/tts_bundle/`. Run `npm run build:wails:tts` for the local test executable. The build checks the two pinned hashes. The Go executable embeds both images. Its private worker uses a temporary directory under local application data, verifies the files again and loads by absolute path. The development build omits these libraries. The portable build uses the same pinned hashes and needs no manual staging.

The portable and speech builds include local recognition and synthesis. Use Settings > Voice to install and select models for dictation, listening and speaking. An explicitly pinned `providers.local.sttSha256` still selects the external recognition tool. If a download differs from the catalog size or SHA-256, installation stops. Keep the model outside the repository. Sherpa ONNX is Apache-2.0 and ONNX Runtime is MIT. Review third-party notices and the separate model, voice and language-data terms before any redistribution, including eSpeak NG's GPL terms.

## Try the embedded Web client

1. After building, run `npm run dev` (also `npm run dev:win` on Windows). Keep it running. Open [localhost:6868](http://localhost:6868) on this machine.
2. In a second private terminal at the repository root run `npm run --silent cli -- --json access invite --add-device owner`.
3. Choose **Direct connection** → **URI**. Paste the full `links.local` value, then connect. Keep this single-use invitation private. Reload to reuse the browser’s valid device authorization.
4. Check `npm run cli -- daemon status` and stop the foreground process with `npm run cli -- daemon stop`.

The development commands share `.dev/byspace-home` and initially use `127.0.0.1:6868`. Web development explicitly enables the UI and disables Relay. Run the executable directly with `--help` for normal use. A new regular installation uses `~/.byspace` and port 6867 with Web and Relay off. Do not point it at an upstream installation. See also the [Docker guide](public-docs/server/docker.md).

After Go-only edits, run `npm run build:wails` (desktop) or `npm run build:go` (headless) to reuse the exports. Rebuild fully after Expo changes. Run `npm run test:entry` after building. `npm test` runs `npm run test:go` (`go test ./cmd/... ./internal/... ./third_party/...`) followed by `npm run test:workspaces` (JavaScript workspaces). Check the headless entry separately with `go test -tags headless ./cmd/byspace -run TestHeadlessEntryPoint`.

## Attribution

Derived from [PASEO](https://github.com/getpaseo/paseo) by Mohamed Boudra and contributors. See the [Apache-2.0 license](LICENSE) and [third-party notices](third_party/).
