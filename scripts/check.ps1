# Tests are local. No device registration, transfers or package downloads.
[CmdletBinding()]
param(
    [string]$GoExe = 'go',
    [switch]$CheckV2
)

$ErrorActionPreference = 'Stop'
$compiler = (Get-Command -Name $GoExe -CommandType Application -ErrorAction Stop).Source
$settings = 'GOTOOLCHAIN','GOOS','GOARCH','CGO_ENABLED','GOPROXY','GOENV','GOFLAGS','GOWORK'
$saved = @{}
foreach ($name in $settings) {
    $saved[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}

function Invoke-ArchiverGo {
    & $compiler @args
    if ($LASTEXITCODE -ne 0) { throw "go $args failed ($LASTEXITCODE)" }
}

Push-Location -LiteralPath (Split-Path -Parent $PSScriptRoot)
try {
    $env:GOTOOLCHAIN = 'local'
    $env:GOENV = 'off'
    $env:GOFLAGS = $null
    $env:GOWORK = 'off'
    $env:CGO_ENABLED = '0'
    $env:GOPROXY = 'off'
    $env:GOOS = $null
    $env:GOARCH = $null
    Invoke-ArchiverGo version
    Invoke-ArchiverGo test -count=1 -trimpath .
    $manifest = @{}
    if ($CheckV2) {
        foreach ($line in (Get-Content -LiteralPath 'docs/validation/v2/binaries.sha256')) {
            $hash, $relativePath = $line -split '  ', 2
            $manifest[$relativePath] = $hash
        }
    }
    foreach ($target in 'windows-amd64','linux-amd64','linux-arm64') {
        $env:GOOS, $env:GOARCH = $target.Split('-')
        Invoke-ArchiverGo vet .
        $binary = if ($env:GOOS -eq 'windows') { 'receive.exe' } else { 'send' }
        $path = "$target/$binary"
        $out = "build/$path"
        Invoke-ArchiverGo build -buildvcs=false -trimpath -ldflags '-s -w' -o $out .
        $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $out).Hash.ToLowerInvariant()
        if ($CheckV2 -and $manifest[$path] -ne $actual) { throw "V2 hash mismatch for $path ($actual)" }
        Write-Output "$actual  $out"
    }
} finally {
    foreach ($name in $settings) {
        [Environment]::SetEnvironmentVariable($name, $saved[$name], 'Process')
    }
    Pop-Location
}
