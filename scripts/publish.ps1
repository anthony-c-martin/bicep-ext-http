#!/usr/bin/env pwsh
[cmdletbinding()]
param(
   [Parameter(Mandatory=$true)][string]$Target,
   [Parameter(Mandatory=$false)][string]$Version
)

$ErrorActionPreference = "Stop"

function ExecSafe([scriptblock] $ScriptBlock) {
  & $ScriptBlock
  if ($LASTEXITCODE -ne 0) {
      exit $LASTEXITCODE
  }
}

$root="$PSScriptRoot/../src"

# prefer bicep from $PATH, fall back to ~/.azure/bin/bicep
$bicepCmd = if (Get-Command bicep -ErrorAction SilentlyContinue) { "bicep" } else { "$HOME/.azure/bin/bicep" }

$ldflags = if ($Version) { "-X main.extensionVersion=$Version" } else { "" }

function Build([string]$GoOS, [string]$GoArch, [string]$Output) {
  $env:GOOS = $GoOS
  $env:GOARCH = $GoArch
  try {
    ExecSafe { go build -C $root -ldflags $ldflags -o $Output }
  } finally {
    Remove-Item Env:GOOS, Env:GOARCH
  }
}

# build various flavors
Build "darwin" "arm64" "build/http-osx-arm64"
Build "linux" "amd64" "build/http-linux-x64"
Build "linux" "arm64" "build/http-linux-arm64"
Build "windows" "amd64" "build/http-win-x64.exe"
Build "windows" "arm64" "build/http-win-arm64.exe"

# publish to the registry
ExecSafe { & $bicepCmd publish-extension `
  --bin-osx-arm64 "$root/build/http-osx-arm64" `
  --bin-linux-x64 "$root/build/http-linux-x64" `
  --bin-linux-arm64 "$root/build/http-linux-arm64" `
  --bin-win-x64 "$root/build/http-win-x64.exe" `
  --bin-win-arm64 "$root/build/http-win-arm64.exe" `
  --target "$Target" `
  --force }
