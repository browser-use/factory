#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
export npm_config_fund=false npm_config_update_notifier=false
for tool in go node npm; do
    command -v "$tool" >/dev/null || { printf '%s is required\n' "$tool" >&2; exit 1; }
done
node -e 'process.exit(Number(process.versions.node.split(".")[0]) >= 24 ? 0 : 1)' ||
    { printf 'Node.js 24 or later is required (found %s)\n' "$(node --version)" >&2; exit 1; }

# bun runs the channel that brings web-app messages to Front desk (jobs/frontdesk-channel)
bun_version=1.4.5
if ! command -v bun >/dev/null; then
    npm install --global --prefix "$HOME/.local" --no-audit --ignore-scripts "bun@$bun_version"  # its binary needs no install script
    case ":$PATH:" in
    *":$HOME/.local/bin:"*) ;;
    *) printf 'Installed bun %s in %s/.local/bin: add that folder to PATH in your shell profile\n' "$bun_version" "$HOME" ;;
    esac
fi

mkdir -p "$root/dist"
cd "$root"
(cd jobs/frontdesk-service && go build -o ../../dist/frontdesk-service ./cmd/frontdesk-service)
(cd factory-gate && go build -o ../dist/factory-gate .)
(cd factory-ui && npm ci && npm run build)

printf 'Go binaries: %s/dist\nWeb server: %s/factory-ui/.output/server/index.mjs\n' "$root" "$root"
