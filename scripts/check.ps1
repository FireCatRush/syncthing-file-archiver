[CmdletBinding()]
param(
    [switch]$Integration,
    [switch]$Offline,
    [string]$ReleaseDir
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$go = Join-Path $root 'tools/go/bin/go.exe'
if (-not (Test-Path -LiteralPath $go)) {
    $go = (Get-Command go -CommandType Application -TotalCount 1).Source
}
$bin = Split-Path -Parent $go
$format = Join-Path $bin 'gofmt'
$names = @('GOWORK','GOTOOLCHAIN','GOPROXY','GOOS','GOARCH','CGO_ENABLED','SFA_RELEASE_DIR','SFA_TEST_SERVER','PATH')
$old = @{}
foreach ($key in $names) {
    $old[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
}

function Invoke-ProjectGo {
    & $go @args
    if ($LASTEXITCODE -ne 0) { throw "go $args failed ($LASTEXITCODE)" }
}

Push-Location -LiteralPath $root
try {
    $env:PATH = $bin + [IO.Path]::PathSeparator + $env:PATH
    $env:GOWORK = 'off'
    $env:GOTOOLCHAIN = 'local'
    $env:GOPROXY = 'off'
    $env:CGO_ENABLED = '0'
    $env:GOOS = $null
    $env:GOARCH = $null
    $env:SFA_RELEASE_DIR = $null
    $env:SFA_TEST_SERVER = $null
    Invoke-ProjectGo version
    $changed = & $format -l version.go cmd internal
    if ($LASTEXITCODE -ne 0 -or $changed) { throw "Run gofmt on $changed" }
    Invoke-ProjectGo vet ./...
    Invoke-ProjectGo test -count=1 -trimpath ./...
    foreach ($target in @('windows/amd64', 'linux/amd64', 'linux/arm64')) {
        $env:GOOS, $env:GOARCH = $target.Split('/')
        Write-Output "Checking $target"
        Invoke-ProjectGo vet ./cmd/... ./internal/...
        Invoke-ProjectGo build -trimpath -buildvcs=false ./cmd/server ./cmd/client
    }
    $env:GOOS = $null
    $env:GOARCH = $null
    if ($Integration -and !$ReleaseDir) {
        $flags = @('-preview')
        if ($Offline) { $flags += '-offline' }
        Invoke-ProjectGo run ./cmd/release @flags
        $ReleaseDir = 'build/preview'
    }
    if ($ReleaseDir) {
        $env:SFA_RELEASE_DIR = (Resolve-Path -LiteralPath $ReleaseDir).Path
        Invoke-ProjectGo test -v -count=1 -trimpath -timeout 6m ./internal/integration
    }
}
finally {
    foreach ($key in $names) {
        [Environment]::SetEnvironmentVariable($key, $old[$key], 'Process')
    }
    Pop-Location
}
