#!/bin/zsh
set -euo pipefail

repo_root="${0:A:h:h}"
plist_src="$repo_root/templates/local.zhuanz.agentmesh-builder.plist"
plist_dst="$HOME/Library/LaunchAgents/local.zhuanz.agentmesh-builder.plist"
uid="$(id -u)"

mkdir -p "$repo_root/.gemini-task" "$HOME/Library/LaunchAgents"
chmod +x "$repo_root/scripts/host-runner.sh"
touch "$repo_root/.gemini-task/build.trigger"

cp "$plist_src" "$plist_dst"
launchctl bootout "gui/$uid/local.zhuanz.agentmesh-builder" 2>/dev/null || true
launchctl bootstrap "gui/$uid" "$plist_dst"

echo "Installed & loaded: local.zhuanz.agentmesh-builder"
echo "Watching: $repo_root/.gemini-task/build.trigger"
