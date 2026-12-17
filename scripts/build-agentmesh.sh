#!/bin/zsh
set -euo pipefail

root="${0:A:h:h}"
out="${1:-$HOME/.local/state/agentmesh/bin/agentmesh.next}"
identity="${AGENTMESH_SIGN_IDENTITY:-Apple Development: Shijian Wu (GBQBRJVSBU)}"

cd "$root"
go test -race ./...
go vet ./...
go build -ldflags="-s -w" -o "$out" ./cmd/agentmesh
chmod 700 "$out"
codesign --force --timestamp=none --sign "$identity" --identifier com.zhuanz.agentmesh "$out"
codesign --verify --verbose=2 "$out"
