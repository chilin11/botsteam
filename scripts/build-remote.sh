#!/bin/sh
# Explicit helper-only native asset build. Does NOT build/install the app,
# download/upgrade Pi, enable any validation cell or contact an SSH host.
set -eu
cd "$(dirname "$0")/.."
exec "${GO:-go}" run ./cmd/remote-assets -out "${1:-resources/remote/generated}"
