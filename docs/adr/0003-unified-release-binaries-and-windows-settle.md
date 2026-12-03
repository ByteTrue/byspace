# Unify Release Binaries and Settle Windows Single-Exe into ~/.local/bin

We ship five complete binaries (`darwin/arm64`, `linux/amd64`, `linux/arm64`, `windows/amd64`, `windows/arm64`) plus one multi-arch container image (`ghcr.io/bytetrue/byspace`), removing the `-tags nogui` / `byspace-cli-*` split as well as `darwin/amd64` and `android/arm64`. On Windows, launching the single executable from a download, desktop, or temp location settles it into `%USERPROFILE%\.local\bin\byspace.exe` (upgrading any legacy `-tags nogui` CLI binary in place) and forwards execution there.

## Considered Options

- **Keep separate `byspace-cli-*` and desktop binaries**: rejected because all binaries already embed the web UI and support CLI flags alongside server/relay modes, so splitting them duplicated release artifacts, installer flags, and self-update asset resolution.
- **Settle Windows into `%LOCALAPPDATA%\Programs\BySpace`**: rejected as the default because `install.ps1` and user-local CLI conventions already standardize on `%USERPROFILE%\.local\bin\byspace.exe`; consolidating on `.local\bin` avoids two `byspace.exe` copies shadowing each other on `PATH` and eliminates `.cmd` shim wrappers.

## Consequences

- `CGO_ENABLED=0` continues to build Linux and Windows binaries (and Docker images) directly from the unified codebase; only `darwin/arm64` requires CGO for the Cocoa system tray.
- Windows uninstallation in future work must remove only BySpace's own files inside `.local\bin` rather than deleting the directory.
- Linux keeps its existing no-op tray stub (`tray_other.go`) and skips auto-opening a browser when no display server is present.
