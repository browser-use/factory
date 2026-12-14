#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
for tool in go node npm; do
    command -v "$tool" >/dev/null || { printf '%s is required\n' "$tool" >&2; exit 1; }
done

mkdir -p "$root/dist"
cd "$root"
(cd jobs/frontdesk-service && go build -o ../../dist/frontdesk-service ./cmd/frontdesk-service)
(cd factory-gate && go build -o ../dist/factory-gate .)
(cd factory-ui && npm ci && npm run build)

printf 'Go binaries: %s/dist\nWeb server: %s/factory-ui/.output/server/index.mjs\n' "$root" "$root"
