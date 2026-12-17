#!/bin/zsh
set -euo pipefail

root="${0:A:h}"
build_dir="$root/AgentMeshApp/.build/release"
app_dir="$root/AgentMesh.app"
identity="${AGENTMESH_APP_SIGN_IDENTITY:-Apple Development: Shijian Wu (GBQBRJVSBU)}"

if [[ ! -f "$root/assets/AppIcon.icns" ]]; then
    swift "$root/make-app-icon.swift"
fi

swift build -c release --package-path "$root/AgentMeshApp" --product AgentMeshApp
rm -rf "$app_dir"
mkdir -p "$app_dir/Contents/MacOS" "$app_dir/Contents/Resources"
cp "$build_dir/AgentMeshApp" "$app_dir/Contents/MacOS/AgentMeshApp"
cp "$root/assets/AppIcon.icns" "$app_dir/Contents/Resources/AppIcon.icns"
cat > "$app_dir/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleDisplayName</key><string>AgentMesh</string>
    <key>CFBundleExecutable</key><string>AgentMeshApp</string>
    <key>CFBundleIconFile</key><string>AppIcon</string>
    <key>CFBundleIdentifier</key><string>com.zhuanz.agentmesh.app</string>
    <key>CFBundleName</key><string>AgentMesh</string>
    <key>CFBundlePackageType</key><string>APPL</string>
    <key>CFBundleShortVersionString</key><string>0.1.0</string>
    <key>CFBundleVersion</key><string>1</string>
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
open "$app_dir"
