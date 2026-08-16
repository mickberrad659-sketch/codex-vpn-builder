# codex-vpn-builder

`codex-vpn` starts a local Xray VLESS/Reality proxy, launches an embedded Codex
CLI through it, and installs a private `auth.json` only when
`~/.codex/auth.json` does not already exist. Linux x86_64 (including CachyOS)
is the supported runtime target.

## Local setup and build

The repository intentionally contains no credentials or vendor binaries. Keep
the existing local `assets/` payload directory beside the source, copy the
example configuration, and build:

```sh
cp .env.example .env
# edit .env: point CODEX_VPN_AUTH_FILE at your private auth.json if needed
chmod +x build.sh
./build.sh
```

The script produces Linux (`dist/codex-vpn`), Windows
(`dist/codex-vpn.exe`), and macOS universal-equivalent separate arm64/amd64
files. The latter three are cross-compiled wrappers only: this checkout embeds
Linux x86_64 Codex/Xray payloads, so they exit with a clear unsupported-platform
message. To make them usable, replace every embedded executable in `assets/`
with vendor binaries for that target and build on/test that OS.

## Configuration

`.env` is ignored by Git. Its values are read at startup; process environment
and command-line arguments take precedence.

```dotenv
CODEX_VPN_AUTH_FILE=/absolute/path/to/auth.json
CODEX_VPN_PROXY=vpn.example.org:443
```

`CODEX_VPN_PROXY` replaces only the VLESS endpoint; the remaining current
Reality/VLESS profile values stay as built-in defaults. For a one-off launch,
use the equivalent launcher options before Codex arguments:

```sh
./dist/codex-vpn --auth-file /path/to/auth.json --proxy vpn.example.org:443
./dist/codex-vpn --launcher-help
```

Providing `CODEX_VPN_AUTH_FILE` or `--auth-file` intentionally replaces
`~/.codex/auth.json`; without either, an existing login is preserved.

## Run and verify (Linux/CachyOS)

```sh
./dist/codex-vpn --self-test
./dist/codex-vpn exec --skip-git-repo-check 'echo Codex is working'
```

`--self-test` verifies that Xray accepts local connections, reaches the OpenAI
API through the tunnel, and that the embedded Codex executable starts. Runtime
files are private under `~/.local/share/codex-vpn`; temporary Codex files use
`~/.cache/codex-vpn`.
