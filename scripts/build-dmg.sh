#!/bin/zsh
set -euo pipefail

repo_root="${0:A:h:h}"
version="${AGENTMESH_VERSION:-0.4.0}"
app_path="$repo_root/macapp/AgentMesh.app"
dist_dir="$repo_root/dist"
dmg_path="$dist_dir/AgentMesh-${version}.dmg"
staging_dir="$(mktemp -d)"

cleanup() {
    rm -rf "$staging_dir"
}
trap cleanup EXIT

AGENTMESH_NO_OPEN=1 "$repo_root/macapp/build-macos-app.sh"

mkdir -p "$dist_dir"
cp -R "$app_path" "$staging_dir/AgentMesh.app"
ln -s /Applications "$staging_dir/Applications"

rm -f "$dmg_path"
hdiutil create \
    -volname "AgentMesh ${version}" \
    -srcfolder "$staging_dir" \
    -ov \
    -format UDZO \
    "$dmg_path"

echo "DMG created: $dmg_path"
