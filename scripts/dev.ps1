$ErrorActionPreference = "Stop"
Push-Location -LiteralPath (Split-Path -Parent $PSScriptRoot)
try {
    npm.cmd run dev:server
    exit $LASTEXITCODE
} finally {
    Pop-Location
}
