#!/bin/zsh
set -euo pipefail

root="${0:A:h:h}"
out="${1:-$HOME/.local/state/agentmesh/bin/agentmesh.next}"
sign_id="${AGENTMESH_SIGN_IDENTIFIER:-com.zhuanz.agentmesh}"

if [[ -n "${AGENTMESH_SIGN_IDENTITY:-}" ]]; then
    identity="$AGENTMESH_SIGN_IDENTITY"
else
    detected="$(security find-identity -v -p codesigning 2>/dev/null | sed -n 's/.*"\(Apple Development: [^"]*\)".*/\1/p' | head -n 1 || true)"
    identity="${detected:--}"
fi

cd "$root"
go test -race ./...
go vet ./...
go build -ldflags="-s -w" -o "$out" ./cmd/agentmesh
chmod 700 "$out"
codesign --force --timestamp=none --sign "$identity" --identifier "$sign_id" "$out"
codesign --verify --verbose=2 "$out"
