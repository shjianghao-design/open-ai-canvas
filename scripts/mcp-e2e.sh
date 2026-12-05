#!/usr/bin/env bash
# MCP 端到端验证脚本：覆盖 OAuth 2.1 授权链 + MCP 协议面 + scope 裁剪 + 安全回归。
#
# 用法：
#   BASE_URL=http://127.0.0.1:18099 ./scripts/mcp-e2e.sh
#
# 前置：
#   CANVAS_MCP_ENABLED=true
#   CANVAS_PUBLIC_BASE_URL=<BASE_URL>
#   服务已启动，且已注册测试账号（见 REG_EMAIL / REG_PASSWORD）。
set -uo pipefail

BASE_URL="${BASE_URL:-http://127.0.0.1:18099}"
TMPJAR="$(mktemp -t mcp-e2e-jar.XXXXXX)"
trap 'rm -f "$TMPJAR"' EXIT
REG_EMAIL="${REG_EMAIL:-mcp-e2e-$(date +%s)@example.com}"
REG_USER="${REG_USER:-mcpe2e$(date +%s)}"
REG_PASSWORD="${REG_PASSWORD:-McpE2e!Passw0rd}"
REDIRECT_URI="http://127.0.0.1:3399/callback"

PASS=0
FAIL=0
ok()   { PASS=$((PASS+1)); printf '  \033[32mPASS\033[0m %s\n' "$1"; }
bad()  { FAIL=$((FAIL+1)); printf '  \033[31mFAIL\033[0m %s\n' "$1"; [ -n "${2:-}" ] && printf '        %s\n' "$2"; }
head1() { printf '\n\033[1m%s\033[0m\n' "$1"; }

json_get() { python -c "import sys,json;d=json.load(sys.stdin);print(eval('d'+sys.argv[1]))" "$1" 2>/dev/null; }

# ---------------------------------------------------------------- 1. 未授权探测
head1 "1. 未授权请求必须返回 401 且带 resource_metadata"

HDRS=$(curl -sS -D - -o /dev/null -X POST "$BASE_URL/mcp" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}' 2>/dev/null)

if printf '%s' "$HDRS" | grep -qi '^HTTP/1.1 401'; then ok "无令牌访问 /mcp 返回 401"; else bad "无令牌访问 /mcp 返回 401" "$(printf '%s' "$HDRS" | head -1)"; fi
if printf '%s' "$HDRS" | grep -qi 'WWW-Authenticate:.*resource_metadata='; then ok "401 带 WWW-Authenticate: resource_metadata"; else bad "401 带 WWW-Authenticate: resource_metadata"; fi

# ---------------------------------------------------------------- 2. 元数据发现
head1 "2. OAuth 元数据发现（RFC 9728 / RFC 8414）"

PRM=$(curl -sS "$BASE_URL/.well-known/oauth-protected-resource" 2>/dev/null)
if [ "$(printf '%s' "$PRM" | json_get "['resource']")" != "" ]; then ok "资源元数据返回 resource"; else bad "资源元数据返回 resource" "$PRM"; fi
AC=$(printf '%s' "$PRM" | json_get "['authorization_servers'][0]")
if [ -n "$AC" ]; then ok "资源元数据暴露 authorization_servers=$AC"; else bad "资源元数据暴露 authorization_servers"; fi

ASM=$(curl -sS "$BASE_URL/.well-known/oauth-authorization-server/oauth" 2>/dev/null)
for f in authorization_endpoint token_endpoint registration_endpoint; do
  v=$(printf '%s' "$ASM" | json_get "['$f']")
  if [ -n "$v" ]; then ok "AS 元数据含 $f"; else bad "AS 元数据含 $f" "$ASM"; fi
done
if printf '%s' "$ASM" | grep -q 'S256'; then ok "AS 元数据声明 PKCE S256"; else bad "AS 元数据声明 PKCE S256"; fi

# 子路径形式（宿主按资源路径探测）
SUB=$(curl -sS -o /dev/null -w '%{http_code}' "$BASE_URL/.well-known/oauth-protected-resource/mcp" 2>/dev/null)
if [ "$SUB" = "200" ]; then ok "子路径资源元数据 /mcp 可达"; else bad "子路径资源元数据 /mcp 可达" "HTTP $SUB"; fi

# ---------------------------------------------------------------- 3. 动态客户端注册
head1 "3. 动态客户端注册（RFC 7591），含宿主附加字段"

REG=$(curl -sS -X POST "$BASE_URL/oauth/register" \
  -H 'Content-Type: application/json' \
  -d "{\"client_name\":\"WorkBuddy E2E\",\"redirect_uris\":[\"$REDIRECT_URI\"],\"grant_types\":[\"authorization_code\",\"refresh_token\"],\"response_types\":[\"code\"],\"token_endpoint_auth_method\":\"none\",\"scope\":\"mcp:read\",\"logo_uri\":\"https://example.com/logo.png\",\"software_id\":\"wb\",\"software_version\":\"1.0\"}" 2>/dev/null)

CLIENT_ID=$(printf '%s' "$REG" | json_get "['client_id']")
if [ -n "$CLIENT_ID" ]; then ok "DCR 返回 client_id（忽略未知字段）"; else bad "DCR 返回 client_id" "$REG"; fi

# 拒绝机密客户端
SEC=$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$BASE_URL/oauth/register" \
  -H 'Content-Type: application/json' \
  -d '{"client_name":"bad","redirect_uris":["http://x/cb"],"token_endpoint_auth_method":"client_secret_basic"}' 2>/dev/null)
if [ "$SEC" = "400" ]; then ok "拒绝 token_endpoint_auth_method!=none"; else bad "拒绝机密客户端注册" "HTTP $SEC"; fi

# ---------------------------------------------------------------- 4. 登录态 + 授权码
head1 "4. 授权码流程（需登录态 + PKCE）"

REG_OUT=$(curl -sS -c "$TMPJAR" -X POST "$BASE_URL/api/auth/register" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"$REG_EMAIL\",\"password\":\"$REG_PASSWORD\",\"username\":\"$REG_USER\",\"acceptedTerms\":true}" 2>/dev/null)
LOGIN=$(curl -sS -c "$TMPJAR" -X POST "$BASE_URL/api/auth/login" \
  -H 'Content-Type: application/json' \
  -d "{\"username\":\"$REG_USER\",\"password\":\"$REG_PASSWORD\"}" 2>/dev/null)
if grep -q 'open_ai_canvas_session' "$TMPJAR" 2>/dev/null; then ok "登录成功并取得会话 Cookie"; else bad "登录成功并取得会话 Cookie" "$LOGIN"; fi

VERIFIER="e2e-verifier-$(head -c 32 /dev/urandom | base64 | tr -d '=+/' | head -c 43)"
CHALLENGE=$(printf '%s' "$VERIFIER" | openssl dgst -sha256 -binary | openssl base64 -A | tr '+/' '-_' | tr -d '=')

AUTH_LOC=$(curl -sS -b "$TMPJAR" -o /dev/null -D - -X GET \
  "$BASE_URL/oauth/authorize?client_id=$CLIENT_ID&redirect_uri=$REDIRECT_URI&response_type=code&scope=mcp:read&state=st123&code_challenge=$CHALLENGE&code_challenge_method=S256" 2>/dev/null \
  | grep -i '^location:' | tr -d '\r' | sed 's/^[Ll]ocation: //')

CODE=$(printf '%s' "$AUTH_LOC" | sed -n 's/.*[?&]code=\([^&]*\).*/\1/p')
STATE=$(printf '%s' "$AUTH_LOC" | sed -n 's/.*[?&]state=\([^&]*\).*/\1/p')
if [ -n "$CODE" ]; then ok "授权端点签发 code"; else bad "授权端点签发 code" "$AUTH_LOC"; fi
if [ "$STATE" = "st123" ]; then ok "回调保留 state"; else bad "回调保留 state" "state=$STATE"; fi

# 错误 verifier 必须拒绝（用独立授权码，避免消耗主授权码）
BAD_LOC=$(curl -sS -b "$TMPJAR" -o /dev/null -D - -X GET \
  "$BASE_URL/oauth/authorize?client_id=$CLIENT_ID&redirect_uri=$REDIRECT_URI&response_type=code&scope=mcp:read&code_challenge=$CHALLENGE&code_challenge_method=S256" 2>/dev/null \
  | grep -i '^location:' | tr -d '\r' | sed 's/^[Ll]ocation: //')
BAD_CODE=$(printf '%s' "$BAD_LOC" | sed -n 's/.*[?&]code=\([^&]*\).*/\1/p')
BADV=$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$BASE_URL/oauth/token" \
  -d "grant_type=authorization_code&code=$BAD_CODE&client_id=$CLIENT_ID&redirect_uri=$REDIRECT_URI&code_verifier=wrong-verifier-value-xxxxxxxxxxxxxxxxxxxxx" 2>/dev/null)
if [ "$BADV" = "400" ]; then ok "错误 code_verifier 被拒绝"; else bad "错误 code_verifier 被拒绝" "HTTP $BADV"; fi

# ---------------------------------------------------------------- 5. 换票 + 握手
head1 "5. 令牌交换与 MCP 握手"

TOK=$(curl -sS -X POST "$BASE_URL/oauth/token" \
  -d "grant_type=authorization_code&code=$CODE&client_id=$CLIENT_ID&redirect_uri=$REDIRECT_URI&code_verifier=$VERIFIER" 2>/dev/null)
AT=$(printf '%s' "$TOK" | json_get "['access_token']")
RT=$(printf '%s' "$TOK" | json_get "['refresh_token']")
if [ -n "$AT" ]; then ok "PKCE 换票成功"; else bad "PKCE 换票成功" "$TOK"; fi
if [ -n "$RT" ]; then ok "返回 refresh_token"; else bad "返回 refresh_token" "$TOK"; fi

# 授权码一次性
REUSE=$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$BASE_URL/oauth/token" \
  -d "grant_type=authorization_code&code=$CODE&client_id=$CLIENT_ID&redirect_uri=$REDIRECT_URI&code_verifier=$VERIFIER" 2>/dev/null)
if [ "$REUSE" = "400" ]; then ok "授权码不可重复使用"; else bad "授权码不可重复使用" "HTTP $REUSE"; fi

MCP_CALL() {
  local scope_token="$1"; local payload="$2"
  curl -sS -X POST "$BASE_URL/mcp" \
    -H "Authorization: Bearer $scope_token" \
    -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' \
    -d "$payload" 2>/dev/null
}

INIT=$(MCP_CALL "$AT" '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"e2e","version":"1"}}}')
if printf '%s' "$INIT" | grep -q '"result"'; then ok "initialize 握手成功"; else bad "initialize 握手成功" "$INIT"; fi
if printf '%s' "$INIT" | grep -q '2025-06-18'; then ok "协商协议版本 2025-06-18"; else bad "协商协议版本"; fi

# ---------------------------------------------------------------- 6. scope 裁剪
head1 "6. scope 裁剪（只读 / 读写 / 全量）"

TL=$(MCP_CALL "$AT" '{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}')
N_RO=$(printf '%s' "$TL" | grep -o '"name":"[a-z_]*"' | wc -l | tr -d ' ')
if [ "$N_RO" -ge 1 ]; then ok "tools/list 返回 $N_RO 个工具（mcp:read 档）"; else bad "tools/list 返回工具" "$TL"; fi
if printf '%s' "$TL" | grep -q 'canvas_get_state'; then ok "只读档包含 canvas_get_state"; else bad "只读档包含 canvas_get_state"; fi
if printf '%s' "$TL" | grep -q 'canvas_apply_ops'; then bad "只读档不应包含写工具 canvas_apply_ops"; else ok "只读档正确裁掉写工具"; fi

# 用独立授权码取得任意 scope 档令牌
issue_token() {
  local scope="$1"
  local loc code tok
  loc=$(curl -sS -b "$TMPJAR" -o /dev/null -D - -G \
    --data-urlencode "client_id=$CLIENT_ID" \
    --data-urlencode "redirect_uri=$REDIRECT_URI" \
    --data-urlencode "response_type=code" \
    --data-urlencode "scope=$scope" \
    --data-urlencode "code_challenge=$CHALLENGE" \
    --data-urlencode "code_challenge_method=S256" \
    "$BASE_URL/oauth/authorize" 2>/dev/null \
    | grep -i '^location:' | tr -d '\r' | sed 's/^[Ll]ocation: //')
  code=$(printf '%s' "$loc" | sed -n 's/.*[?&]code=\([^&]*\).*/\1/p')
  [ -z "$code" ] && return 1
  tok=$(curl -sS -X POST "$BASE_URL/oauth/token" \
    -d "grant_type=authorization_code&code=$code&client_id=$CLIENT_ID&redirect_uri=$REDIRECT_URI&code_verifier=$VERIFIER" 2>/dev/null \
    | json_get "['access_token']")
  [ -z "$tok" ] && return 1
  printf '%s' "$tok"
}

AT_RW=$(issue_token "mcp:read mcp:canvas")
if [ -n "$AT_RW" ]; then
  TL_RW=$(MCP_CALL "$AT_RW" '{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}')
  if printf '%s' "$TL_RW" | grep -q 'canvas_apply_ops'; then ok "读写档包含写工具 canvas_apply_ops"; else bad "读写档包含写工具" "$TL_RW"; fi
  if printf '%s' "$TL_RW" | grep -q 'media_draft'; then bad "读写档不应包含 media_draft"; else ok "读写档裁掉生成类工具"; fi
else
  bad "签发 mcp:canvas 档令牌"
fi

AT_FULL=$(issue_token "mcp:read mcp:canvas mcp:generate")
if [ -n "$AT_FULL" ]; then
  TL_FULL=$(MCP_CALL "$AT_FULL" '{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}')
  if printf '%s' "$TL_FULL" | grep -q 'media_draft'; then ok "全量档包含 media_draft"; else bad "全量档包含 media_draft" "$TL_FULL"; fi
  N_FULL=$(printf '%s' "$TL_FULL" | grep -o '"name":"[a-z_]*"' | wc -l | tr -d ' ')
  if [ "$N_FULL" -gt "$N_RO" ]; then ok "全量档工具数($N_FULL) > 只读档($N_RO)"; else bad "全量档工具数应多于只读档" "full=$N_FULL ro=$N_RO"; fi
else
  bad "签发 mcp:generate 档令牌"
fi

# ---------------------------------------------------------------- 7. 刷新轮换 + 重放检测
head1 "7. 刷新令牌轮换与重放检测"

NEW=$(curl -sS -X POST "$BASE_URL/oauth/token" \
  -d "grant_type=refresh_token&refresh_token=$RT&client_id=$CLIENT_ID" 2>/dev/null)
AT2=$(printf '%s' "$NEW" | json_get "['access_token']")
RT2=$(printf '%s' "$NEW" | json_get "['refresh_token']")
if [ -n "$AT2" ] && [ "$AT2" != "$AT" ]; then ok "刷新返回新 access_token"; else bad "刷新返回新 access_token" "$NEW"; fi
if [ "$RT2" != "$RT" ]; then ok "refresh_token 已轮换"; else bad "refresh_token 已轮换"; fi

# 旧 refresh_token 重放 → 应失败并吊销整族
REPLAY=$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$BASE_URL/oauth/token" \
  -d "grant_type=refresh_token&refresh_token=$RT&client_id=$CLIENT_ID" 2>/dev/null)
if [ "$REPLAY" = "400" ] || [ "$REPLAY" = "401" ]; then ok "旧 refresh_token 重放被拒绝"; else bad "旧 refresh_token 重放被拒绝" "HTTP $REPLAY"; fi

# 族被吊销后，新 refresh_token 也应失效
AFTER=$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$BASE_URL/oauth/token" \
  -d "grant_type=refresh_token&refresh_token=$RT2&client_id=$CLIENT_ID" 2>/dev/null)
if [ "$AFTER" = "400" ] || [ "$AFTER" = "401" ]; then ok "重放检测后整族吊销生效"; else bad "重放检测后整族吊销生效" "HTTP $AFTER"; fi

# ---------------------------------------------------------------- 8. 撤销即时生效
head1 "8. 令牌撤销即时生效（安全回归）"

# 用未受族吊销影响的独立令牌验证撤销语义
CODE2_LOC=$(curl -sS -b "$TMPJAR" -o /dev/null -D - -X GET \
  "$BASE_URL/oauth/authorize?client_id=$CLIENT_ID&redirect_uri=$REDIRECT_URI&response_type=code&scope=mcp:read&code_challenge=$CHALLENGE&code_challenge_method=S256" 2>/dev/null \
  | grep -i '^location:' | tr -d '\r' | sed 's/^[Ll]ocation: //')
CODE2=$(printf '%s' "$CODE2_LOC" | sed -n 's/.*[?&]code=\([^&]*\).*/\1/p')
TOK2=$(curl -sS -X POST "$BASE_URL/oauth/token" \
  -d "grant_type=authorization_code&code=$CODE2&client_id=$CLIENT_ID&redirect_uri=$REDIRECT_URI&code_verifier=$VERIFIER" 2>/dev/null)
AT3=$(printf '%s' "$TOK2" | json_get "['access_token']")

if [ -n "$AT3" ]; then
  PRE=$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$BASE_URL/mcp" \
    -H "Authorization: Bearer $AT3" -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' \
    -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}' 2>/dev/null)
  if [ "$PRE" = "200" ]; then ok "撤销前令牌可用"; else bad "撤销前令牌可用" "HTTP $PRE"; fi

  curl -sS -o /dev/null -X POST "$BASE_URL/oauth/revoke" \
    -d "token=$AT3&client_id=$CLIENT_ID" 2>/dev/null

  POST_REV=$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$BASE_URL/mcp" \
    -H "Authorization: Bearer $AT3" -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' \
    -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}' 2>/dev/null)
  if [ "$POST_REV" = "401" ]; then ok "撤销后立刻 401（不再降级放行）"; else bad "撤销后立刻 401" "HTTP $POST_REV"; fi
else
  bad "撤销测试准备独立令牌" "$TOK2"
fi

# ---------------------------------------------------------------- 汇总
head1 "汇总"
printf '  通过 %d / 失败 %d\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ] && exit 0 || exit 1
