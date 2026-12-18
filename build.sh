#!/usr/bin/env bash
# Build the image, versioned after the goatbuilder it carries: goatbuilder
# 0.18.10 gives app version 0.18.10-<commit>, tagged federation:0.18.10 and
# federation:0.18.10-<commit>. The page shows the version on Status.
set -euo pipefail
cd "$(dirname "$0")"
gb=$(sed -n 's|^ARG GOATCORE_TAG=goatbuilder/v||p' Dockerfile)
[ -n "$gb" ] || { echo "no goatbuilder tag in the Dockerfile" >&2; exit 1; }
rev=$(git rev-parse --short HEAD 2>/dev/null || cat REVISION)
version="$gb-$rev"
docker build --build-arg VERSION="$version" -t "federation:$gb" -t "federation:$version" "$@" .
echo "built federation:$version (goatbuilder $gb)"
