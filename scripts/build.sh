#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SRC_DIR="${ROOT_DIR}/src"
OUT_DIR="${ROOT_DIR}/releases"
mkdir -p "$OUT_DIR"

echo "==> Running unit tests..."
cd "$SRC_DIR"
go test -v ./...

echo "==> Building static Linux binaries..."
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "${OUT_DIR}/cyufaststart-linux-amd64" ./cmd/cyufaststart
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o "${OUT_DIR}/cyufaststart-linux-arm64" ./cmd/cyufaststart

echo "==> Staging amd64 binary into deploy/fpk/app/cyufaststart..."
cp "${OUT_DIR}/cyufaststart-linux-amd64" "${ROOT_DIR}/deploy/fpk/app/cyufaststart"
chmod +x "${ROOT_DIR}/deploy/fpk/app/cyufaststart" "${ROOT_DIR}/deploy/fpk/cmd/"*

ls -lh "${OUT_DIR}/cyufaststart-linux-"*
echo "==> Done! Pack fpk on fnOS with: fnpack build --directory deploy/fpk"
