param([switch]$SkipInstall)
$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
try {
    $version = (Get-Content -Raw -LiteralPath 'frontend/package.json' | ConvertFrom-Json).version
    $lockVersions = node -e "const lock = require('./frontend/package-lock.json'); console.log(lock.version, lock.packages[''].version)"
    $manifest = [xml](Get-Content -Raw -LiteralPath 'backend/resources/airtoss.manifest')
    if ($version -notmatch '^\d+\.\d+\.0$' -or $lockVersions -ne "$version $version" -or
        $manifest.assembly.assemblyIdentity.version -ne "$version.0") {
        throw 'Expected matching X.Y.0 package versions and X.Y.0.0 Windows manifest version.'
    }
    $displayVersion = $version -replace '\.0$', ''
    Write-Host "Building AirToss v$displayVersion"
    if (-not $SkipInstall) {
        npm.cmd ci --prefix frontend --no-audit --no-fund
        if ($LASTEXITCODE) { throw 'npm ci failed' }
    }
    npm.cmd run build --prefix frontend
    if ($LASTEXITCODE) { throw 'Frontend build failed' }
    go -C backend run github.com/akavel/rsrc@v0.10.2 -arch amd64 -manifest resources/airtoss.manifest -ico resources/airtoss.ico -o rsrc_windows_amd64.syso
    if ($LASTEXITCODE) { throw 'Windows resources failed' }
    go -C backend test ./...
    if ($LASTEXITCODE) { throw 'Tests failed' }
    $output = Join-Path $PSScriptRoot 'build\bin\AirToss.exe'
    $running = @(Get-Process -Name 'AirToss*' -ErrorAction SilentlyContinue | Select-Object -ExpandProperty Path)
    if ($running -contains $output) {
        $output = Join-Path $PSScriptRoot "build\bin\AirToss-$displayVersion.exe"
        if ($running -contains $output) { throw 'Both output files are running. Exit AirToss from the tray before rebuilding.' }
        Write-Host 'AirToss.exe is running. Building a separate versioned executable.'
    }
    go -C backend build -tags 'desktop,production' -trimpath -ldflags '-s -w -H windowsgui' -o $output .
    if ($LASTEXITCODE) { throw 'AirToss build failed' }
    Get-Item -LiteralPath $output | Select-Object FullName,Length
} finally {
    Pop-Location
}
