#!/bin/zsh
set -euo pipefail

root="${0:A:h}"
repo_root="${root:h}"
build_dir="$root/AgentMeshApp/.build/release"
app_dir="$root/GeminiDeck.app"
bundle_id="${AGENTMESH_BUNDLE_ID:-dev.geminideck.app}"
app_version="${AGENTMESH_VERSION:-0.4.0}"
if [[ -n "${AGENTMESH_APP_SIGN_IDENTITY:-}" ]]; then
    identity="$AGENTMESH_APP_SIGN_IDENTITY"
else
    detected="$(security find-identity -v -p codesigning 2>/dev/null | sed -n 's/.*"\(Apple Development: [^"]*\)".*/\1/p' | head -n 1 || true)"
    if [[ -n "$detected" ]]; then
        identity="$detected"
    else
        identity="-"
        echo "[build-macos-app] Signing identity not found; falling back to ad-hoc (-)"
    fi
fi

if [[ ! -f "$root/assets/AppIcon.icns" || "$root/make-app-icon.swift" -nt "$root/assets/AppIcon.icns" ]]; then
    swift "$root/make-app-icon.swift"
fi

swift build -c release --package-path "$root/AgentMeshApp" --product AgentMeshApp
rm -rf "$app_dir" "$root/AgentMesh.app"
mkdir -p "$app_dir/Contents/MacOS" "$app_dir/Contents/Resources" "$app_dir/Contents/Resources/zh-Hans.lproj"
cp "$build_dir/AgentMeshApp" "$app_dir/Contents/MacOS/AgentMeshApp"
cp "$root/assets/AppIcon.icns" "$app_dir/Contents/Resources/AppIcon.icns"

# 内嵌 agentmesh 后端二进制，使 App 具备双击即用能力（外部已有常驻服务时会自动复用）。
if [[ "${AGENTMESH_SKIP_EMBED_SERVER:-0}" != "1" ]]; then
    export PATH="/opt/homebrew/bin:/usr/local/go/bin:/usr/local/bin:$PATH"
    if command -v go >/dev/null 2>&1; then
        echo "[build-macos-app] Embedding agentmesh server binary..."
        (cd "$repo_root" && go build -o "$app_dir/Contents/Resources/agentmesh" ./cmd/agentmesh)
        chmod 755 "$app_dir/Contents/Resources/agentmesh"
    elif [[ -x "$HOME/.local/state/agentmesh/bin/agentmesh" ]]; then
        cp "$HOME/.local/state/agentmesh/bin/agentmesh" "$app_dir/Contents/Resources/agentmesh"
        chmod 755 "$app_dir/Contents/Resources/agentmesh"
    fi
fi

cat > "$app_dir/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleDevelopmentRegion</key><string>zh-Hans</string>
    <key>CFBundleLocalizations</key>
    <array>
        <string>zh-Hans</string>
        <string>zh_CN</string>
        <string>en</string>
    </array>
    <key>CFBundleDisplayName</key><string>GeminiDeck</string>
    <key>CFBundleExecutable</key><string>AgentMeshApp</string>
    <key>CFBundleIconFile</key><string>AppIcon</string>
    <key>CFBundleIdentifier</key><string>${bundle_id}</string>
    <key>CFBundleName</key><string>GeminiDeck</string>
    <key>CFBundlePackageType</key><string>APPL</string>
    <key>CFBundleShortVersionString</key><string>${app_version}</string>
    <key>CFBundleVersion</key><string>4</string>
    <key>LSMinimumSystemVersion</key><string>14.0</string>
    <key>NSHighResolutionCapable</key><true/>
    <key>NSAppTransportSecurity</key>
    <dict>
        <key>NSAllowsLocalNetworking</key><true/>
    </dict>
</dict>
</plist>
PLIST

codesign --force --deep --timestamp=none --sign "$identity" "$app_dir"
if [[ "${AGENTMESH_NO_OPEN:-0}" != "1" ]]; then
    open "$app_dir"
fi
