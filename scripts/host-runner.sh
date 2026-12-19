#!/bin/zsh
set -euo pipefail

repo_root="/Users/Zhuanz/Documents/project/gemini-mcp"
task_dir="$repo_root/.gemini-task"
trigger_file="$task_dir/build.trigger"
nonce_file="$task_dir/build.last-nonce"
status_file="$task_dir/build.status"
log_file="$task_dir/build.log"
lock_dir="$task_dir/build.lock"

export PATH="/opt/homebrew/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

mkdir -p "$task_dir"
[[ -f "$trigger_file" ]] || exit 0

raw="$(head -n 1 "$trigger_file" | tr -d '\r' | xargs || true)"
[[ -n "$raw" ]] || exit 0

nonce="${raw%% *}"
target="${raw#* }"
if [[ "$nonce" == "$target" ]]; then
    # 未传 nonce 时拒绝执行，避免重复触发
    exit 0
fi

last_nonce=""
if [[ -f "$nonce_file" ]]; then
    last_nonce="$(cat "$nonce_file" 2>/dev/null || true)"
fi
if [[ "$nonce" == "$last_nonce" ]]; then
    exit 0
fi

# 严格白名单校验，禁止执行任意命令
case "$target" in
    app|deploy|all|dmg|doctor|test)
        ;;
    *)
        echo "REJECTED $nonce invalid_target=$target" > "$status_file"
        echo "$nonce" > "$nonce_file"
        exit 0
        ;;
esac

# 简易目录原子锁，防止并发重复构建
if ! mkdir "$lock_dir" 2>/dev/null; then
    exit 0
fi
cleanup() {
    rmdir "$lock_dir" 2>/dev/null || true
}
trap cleanup EXIT

echo "$nonce" > "$nonce_file"
echo "RUNNING $nonce $target $(date '+%Y-%m-%d %H:%M:%S')" > "$status_file"

{
    echo "=== START $nonce make $target ($(date '+%Y-%m-%d %H:%M:%S')) ==="
    cd "$repo_root"
    set +e
    make "$target"
    rc=$?
    set -e
    echo "=== EXIT_CODE: $rc ($(date '+%Y-%m-%d %H:%M:%S')) ==="
} > "$log_file" 2>&1

rc="$(awk '/=== EXIT_CODE:/ {print $3}' "$log_file" | tail -n 1)"
rc="${rc:-1}"
echo "DONE $nonce $target exit=$rc $(date '+%Y-%m-%d %H:%M:%S')" > "$status_file"
