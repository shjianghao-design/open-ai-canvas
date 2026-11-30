#!/bin/sh
# canvas-web-entrypoint.sh 的回归测试。
#
# 背景：发布锁曾用 mkdir 目录实现。进程被 SIGKILL / OOM / 断电时锁目录不会释放，
# 之后每次容器启动都 "mkdir: File exists" 直接 exit 1，进入无限重启。
# 升级流程里 docker compose up --wait 必然超时 → 自动回滚 → 但库已升到新
# schema，旧镜像拒绝连接，最终变成 manual_intervention 且站点整体不可用。
#
# 本脚本在临时目录里直接跑 entrypoint 的发布段（把末尾的 exec nginx 替换掉），
# 断言：干净目录、旧版目录锁残留、stage 残留、真实锁争用四种情况都能正确发布。
# 不依赖 docker，可在 CI 的 ubuntu-latest 上直接运行。
set -eu

entrypoint=${1:-docker/canvas-web-entrypoint.sh}
test -f "$entrypoint" || { echo "missing entrypoint: $entrypoint" >&2; exit 1; }

# 该脚本验证的是 BusyBox/Alpine 下的发布锁语义，需要 flock 与 POSIX shell。
# Windows/MinGW 的 Git Bash 没有 flock，语义也无法等价复现，直接跳过而不是
# 制造假红；真正的门禁在 ubuntu-latest CI 上执行。
if ! command -v flock >/dev/null 2>&1; then
    echo "skip: flock 不可用（非 Linux 环境），该用例只在 CI 上执行"
    exit 0
fi

# CRLF 会让 shebang 变成 "#!/bin/sh\r"，容器报 no such file or directory 并反复重启。
if grep -q "$(printf '\r')" "$entrypoint"; then
    echo "$entrypoint contains CRLF line endings" >&2
    exit 1
fi
sh -n "$entrypoint"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

body="$work/entrypoint-body.sh"
sed -e 's|^exec nginx.*|echo PUBLISH_DONE|' "$entrypoint" > "$body"
chmod +x "$body"

failures=0
fail() { echo "FAIL [$1]: $2" >&2; failures=$((failures + 1)); }

# run_case <name> <setup-fn>
run_case() {
    name=$1
    setup=$2
    root="$work/$name"
    html="$root/html"
    rel="$root/rel"
    rm -rf "$root"
    mkdir -p "$html" "$rel/assets"
    printf '<html>NEW</html>\n' > "$rel/index.html"
    printf 'a\n' > "$rel/assets/a.js"
    printf '<html>OLD</html>\n' > "$html/index.html"
    "$setup" "$html" >/dev/null 2>&1 || true

    if ! output=$(CANVAS_WEB_RELEASE_DIR="$rel" CANVAS_WEB_HTML_DIR="$html" \
        CANVAS_WEB_PUBLISH_LOCK_TIMEOUT=3 sh "$body" 2>&1); then
        fail "$name" "entrypoint exited non-zero: $output"
        return
    fi
    case "$output" in
        *PUBLISH_DONE*) : ;;
        *) fail "$name" "publish did not complete: $output"; return ;;
    esac
    index=$(cat "$html/index.html")
    if [ "$index" != '<html>NEW</html>' ]; then
        fail "$name" "index.html was not published: $index"
        return
    fi
    if [ ! -f "$html/assets/a.js" ]; then
        fail "$name" "assets/a.js missing after publish"
        return
    fi
    # 旧版锁目录必须是普通文件（内核 flock 锁），不能是目录
    if [ -d "$html/.canvas-publish-lock" ]; then
        fail "$name" "legacy lock directory was not converted to a file lock"
        return
    fi
    for leftover in "$html"/.canvas-stage.*; do
        if [ -e "$leftover" ]; then
            fail "$name" "stale staging directory survived: $leftover"
            return
        fi
    done
    echo "ok   $name"
}

setup_clean() { :; }
setup_legacy_dir_lock() { mkdir -p "$1/.canvas-publish-lock"; }
setup_stage_leftover() {
    mkdir -p "$1/.canvas-stage.ABC123"
    printf 'junk\n' > "$1/.canvas-stage.ABC123/junk"
}

run_case clean setup_clean
run_case legacy-dir-lock setup_legacy_dir_lock
run_case stage-leftover setup_stage_leftover

# 真正持锁的进程必须让后来者等待，而不是让后来者崩溃；
# 释放后必须能拿到锁完成发布。
lock_case="$work/lock-contention"
mkdir -p "$lock_case/html" "$lock_case/rel/assets"
printf '<html>NEW</html>\n' > "$lock_case/rel/index.html"
printf 'a\n' > "$lock_case/rel/assets/a.js"
printf '<html>OLD</html>\n' > "$lock_case/html/index.html"

hold_script="$work/hold.sh"
cat > "$hold_script" <<'HOLD'
#!/bin/sh
set -eu
html=$1
exec 9>"$html/.canvas-publish-lock"
flock -n 9
echo HELD
sleep 3
echo RELEASED
HOLD
chmod +x "$hold_script"

sh "$hold_script" "$lock_case/html" > "$work/hold.log" 2>&1 &
holder=$!
# 等持锁进程真正拿到锁再开始发布，避免时序抖动造成假阴性
i=0
while [ "$i" -lt 50 ]; do
    grep -q HELD "$work/hold.log" 2>/dev/null && break
    i=$((i + 1))
    sleep 0.1
done
if ! grep -q HELD "$work/hold.log" 2>/dev/null; then
    fail "lock-contention" "holder never acquired the lock"
else
    if output=$(CANVAS_WEB_RELEASE_DIR="$lock_case/rel" CANVAS_WEB_HTML_DIR="$lock_case/html" \
        CANVAS_WEB_PUBLISH_LOCK_TIMEOUT=30 sh "$body" 2>&1); then
        case "$output" in
            *PUBLISH_DONE*) echo "ok   lock-contention" ;;
            *) fail "lock-contention" "publish did not complete: $output" ;;
        esac
    else
        fail "lock-contention" "publisher crashed instead of waiting: $output"
    fi
fi
wait "$holder" 2>/dev/null || true

if [ "$failures" -ne 0 ]; then
    echo "canvas-web-entrypoint: $failures case(s) failed" >&2
    exit 1
fi
echo "canvas-web-entrypoint: all cases passed"