#!/bin/bash
set -e

usage="Usage: ./publish.sh <target> [version]"
target=${1:?"Missing target. ${usage}"}
version=${2:-}

root="$(dirname ${BASH_SOURCE[0]})/../src"

# prefer bicep from $PATH, fall back to ~/.azure/bin/bicep
bicep_cmd=$(command -v bicep || echo "$HOME/.azure/bin/bicep")

ldflags=""
if [[ -n "$version" ]]; then
  ldflags="-X main.extensionVersion=$version"
fi

# build various flavors
env GOOS=darwin GOARCH=arm64 go build -C $root -ldflags "$ldflags" -o "build/http-osx-arm64"
env GOOS=linux GOARCH=amd64 go build -C $root -ldflags "$ldflags" -o "build/http-linux-x64"
env GOOS=linux GOARCH=arm64 go build -C $root -ldflags "$ldflags" -o "build/http-linux-arm64"
env GOOS=windows GOARCH=amd64 go build -C $root -ldflags "$ldflags" -o "build/http-win-x64.exe"
env GOOS=windows GOARCH=arm64 go build -C $root -ldflags "$ldflags" -o "build/http-win-arm64.exe"

# publish to the registry
"$bicep_cmd" publish-extension \
  --bin-osx-arm64 "$root/build/http-osx-arm64" \
  --bin-linux-x64 "$root/build/http-linux-x64" \
  --bin-linux-arm64 "$root/build/http-linux-arm64" \
  --bin-win-x64 "$root/build/http-win-x64.exe" \
  --bin-win-arm64 "$root/build/http-win-arm64.exe" \
  --target "$target" \
  --force
