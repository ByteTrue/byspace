---
title: BySpace installation
description: Build and check the local Windows x64 portable evaluation package.
nav: Installation
order: 2
---

# BySpace for Windows

There is no verified public BySpace installer or update channel for this build. The [BySpace source repository](https://github.com/ByteTrue/byspace) contains the build instructions. Upstream PASEO installers, store listings and npm CLI packages belong to a different product.

## Using a local evaluation copy

Use Windows x64 with Microsoft Edge WebView2 Runtime. Keep the entire `BySpace-windows-x64-local` folder together. It contains one program, `byspace.exe`, plus `LICENSE`, `THIRD-PARTY.txt`, `manifest.json` and two guides. Compare the EXE digest with the SHA256 provided separately by the builder before opening it. The manifest checks file integrity but cannot authenticate its own source.

```powershell
Get-FileHash .\byspace.exe -Algorithm SHA256
```

Open `byspace.exe` to use the desktop app. No Node.js or Electron runtime is required on the target PC. This unsigned Windows x64 evaluation copy includes local speech recognition and synthesis. In Settings > Voice, download and select a recognition model for dictation. For voice conversations, also select installed models for Listening and Speaking. It has no installer or tested upgrade path. Keep evaluation copies separate from existing installations. A portable executable can still store user data outside its folder.

## Building from source

Use a clean checkout of the intended revision, Go 1.26 or newer, Node.js 24 with npm and an x64 Visual Studio Developer PowerShell with the Windows SDK and MSVC. Confirm that `rc.exe` and `cvtres.exe` are available. Follow the repository README to install locked dependencies and build both clients with `npm run build:desktop`. With all dependencies cached, run the following from the repository root.

```powershell
npm run build:windows:portable
```

Use only the named folder containing the printed EXE path. Its parent holds intermediate resources. To verify the folder on the build machine, replace the example path below with that folder.

```powershell
node scripts/windows-notices.mjs "build/portable-XXXXXX/BySpace-windows-x64-local"
```

The local build name does not identify a published version. Check the revision, modification flag and license review entries in the manifest. Resolve outstanding notices before any redistribution.
