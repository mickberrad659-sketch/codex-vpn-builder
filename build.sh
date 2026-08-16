#!/usr/bin/env sh
set -eu

# The payload files are deliberately local and gitignored: assets/auth.json is
# personal, while the remaining binaries are large platform vendor payloads.
for file in assets/xray assets/codex assets/codex-code-mode-host assets/rg assets/bwrap assets/zsh assets/codex-package.json assets/auth.json; do
  test -f "$file" || { echo "missing required payload: $file" >&2; exit 1; }
done

mkdir -p dist
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o dist/codex-vpn .
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o dist/codex-vpn.exe .
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags='-s -w' -o dist/codex-vpn-macos-arm64 .
CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o dist/codex-vpn-macos-amd64 .
