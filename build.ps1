param([switch]$SkipInstall)
$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
try {
    if (-not $SkipInstall) {
        npm.cmd ci --prefix frontend --no-audit --no-fund
        if ($LASTEXITCODE) { throw 'npm ci failed' }
    }
    npm.cmd run build --prefix frontend
    if ($LASTEXITCODE) { throw 'Frontend build failed' }
    go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -manifest build/airtoss.manifest -ico build/airtoss.ico -o rsrc_windows_amd64.syso
    if ($LASTEXITCODE) { throw 'Windows resources failed' }
    go test ./...
    if ($LASTEXITCODE) { throw 'Tests failed' }
    go build -tags 'desktop,production' -trimpath -ldflags '-s -w -H windowsgui' -o build/bin/AirToss.exe .
    if ($LASTEXITCODE) { throw 'AirToss build failed' }
    Get-Item -LiteralPath 'build/bin/AirToss.exe' | Select-Object FullName,Length
} finally {
    Pop-Location
}
