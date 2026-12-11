#!/bin/sh
set -eu

release_dir=${CANVAS_WEB_RELEASE_DIR:-/opt/canvas-release}
html_dir=${CANVAS_WEB_HTML_DIR:-/usr/share/nginx/html}
content_dir=${CANVAS_INSPIRATION_BUNDLE_DIR:-/opt/canvas-inspiration-content}
case "${1:-}" in
    install-inspirations) test "$#" -eq 2 || { echo 'Expected install-inspirations <sha256> and ZIP on stdin' >&2; exit 1; }; exec canvas-inspiration-store install "$html_dir" "$2";;
    rollback-inspirations) test "$#" -eq 1 || { echo 'Expected rollback-inspirations' >&2; exit 1; }; exec canvas-inspiration-store rollback "$html_dir";;
    '') ;;
    *) echo "Unknown web command: $1" >&2; exit 1;;
esac
retention_days=${CANVAS_WEB_ASSET_RETENTION_DAYS:-7}
lock_timeout=${CANVAS_WEB_PUBLISH_LOCK_TIMEOUT:-120}
case "$retention_days" in ''|*[!0-9]*|0) echo 'Invalid asset retention days' >&2; exit 1;; esac
case "$lock_timeout" in ''|*[!0-9]*) echo 'Invalid publish lock timeout' >&2; exit 1;; esac
test -s "$release_dir/index.html"

mkdir -p "$html_dir"
# 发布互斥必须用内核 flock，不能用 mkdir 目录锁。
# mkdir 锁在进程被 SIGKILL、OOM 或断电时不会释放，锁目录永久残留；
# 之后每次启动都会 "mkdir: File exists" 直接 exit 1，容器进入无限重启。
# 升级流程里 docker compose up --wait 600 必然超时 → 触发回滚 → 但库已升到新
# schema，旧镜像又拒绝启动，最终落到 manual_intervention，站点整体不可用。
# flock 的锁属于打开的文件描述符，进程一死内核立即释放，不存在残留。
lock_file="$html_dir/.canvas-publish-lock"

# 兼容旧版 mkdir 目录锁：目录形态的锁只可能是历史残留（新版锁是普通文件），
# 直接移除；移除失败说明里面有内容，宁可失败也不并发写。
if test -d "$lock_file"; then
    rmdir "$lock_file" 2>/dev/null || { echo 'Publication lock directory is not empty; inspect it before publishing' >&2; exit 1; }
fi

exec 9>"$lock_file"
# BusyBox 的 flock 不支持 -w 超时参数，只支持 -n 非阻塞，
# 因此用 -n 在既有超时窗口内轮询，避免这里报 illegal option 直接退出。
waited=0
while :; do
    if flock -n 9; then
        break
    fi
    if test "$waited" -ge "$lock_timeout"; then
        echo 'Another publication is active; inspect the publication lock' >&2
        exit 1
    fi
    sleep 1
    waited=$((waited + 1))
done

# 清掉被中断的暂存目录，避免无限堆积占满卷
find "$html_dir" -maxdepth 1 -type d -name '.canvas-stage.*' -exec rm -rf {} + 2>/dev/null || true

# v1.9.x 起灵感的基线内容随镜像携带，发布前按内容摘要落地（在锁内，避免并发写）。
read -r content_digest _ < "$content_dir/SHA256SUMS"
canvas-inspiration-store baseline "$html_dir" "$content_digest" "$content_dir/inspiration-content-v1.zip"
# One writer per volume; do not serve a partial publication after a copy error.
stage=''
cleanup() { test -z "$stage" || rm -rf "$stage"; }
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
stage=$(mktemp -d "$html_dir/.canvas-stage.XXXXXX")
cp -R "$release_dir/." "$stage/"
test -d "$stage/assets"
(cd "$stage" && find assets -type f | LC_ALL=C sort) > "$stage/.canvas-assets"

# Publish complete files by rename on the same filesystem. HTML is switched last.
find "$stage" -type f ! -path "$stage/index.html" ! -path "$stage/.canvas-assets" | while IFS= read -r file; do
    relative=${file#"$stage/"}
    mkdir -p "$html_dir/$(dirname "$relative")"
    if test -f "$html_dir/$relative" && cmp -s "$file" "$html_dir/$relative"; then
        touch "$html_dir/$relative"
    else
        mv -f "$file" "$html_dir/$relative"
        touch "$html_dir/$relative"
    fi
done
if test -f "$html_dir/.canvas-assets-current" && ! cmp -s "$stage/.canvas-assets" "$html_dir/.canvas-assets-current"; then
    cp "$html_dir/.canvas-assets-current" "$html_dir/.canvas-assets-previous"
fi
mv -f "$stage/index.html" "$html_dir/index.html"
mv -f "$stage/.canvas-assets" "$html_dir/.canvas-assets-current"

# Retain current + previous builds unconditionally, and older chunks for 7 days.
# Only prune hashed assets, never application data or non-asset public files.
find "$html_dir/assets" -type f -mtime +"$retention_days" | while IFS= read -r file; do
    relative=${file#"$html_dir/"}
    if grep -Fxq "$relative" "$html_dir/.canvas-assets-current" || { test -f "$html_dir/.canvas-assets-previous" && grep -Fxq "$relative" "$html_dir/.canvas-assets-previous"; }; then
        continue
    fi
    rm -f "$file"
done
cleanup
stage=''
trap - EXIT HUP INT TERM

# 释放发布锁再交给 nginx：nginx 常驻期间必须不持锁，
# 否则下一次滚动升级的新容器要等满 lock_timeout 才能发布。
exec 9>&-

exec nginx -g 'daemon off;'
