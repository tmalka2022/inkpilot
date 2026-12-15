#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
for c in uvx go; do
    command -v "$c" >/dev/null || { echo "build: '$c' is not in PATH" >&2; exit 1; }
done
rm -rf output && mkdir -p output/backend
cp icon.png manifest.json output
# Pinned: an unpinned uvx takes the newest release from PyPI, so the build is not repeatable.
uvx --from pyside6-essentials==6.12.1 pyside6-rcc --binary -o output/resources.rcc application.qrc
(cd backend && CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags='-s -w' -o ../output/backend/entry .)
