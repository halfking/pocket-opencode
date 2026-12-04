#!/usr/bin/env bash
# 本机「接全四路上游」启动 pocketd（dev 旁路登录）。
#
# backend/start-dev.sh 起的是裸后端（只有 LLM 网关配置）；要在真机上走通
# ACC / Companion / Memora / 网关四路，还得把上游的服务密钥配进 pocketd。
# 这四路各用一套鉴权，密钥只存在于各上游进程自己的环境里，本脚本负责：
#   1. 从运行中的上游进程环境里发现密钥（macOS `ps eww`，只能看本用户进程）；
#   2. 带齐 POCKET_* 环境重启 pocketd；
#   3. 起来后打印四路接线日志，并提示跑 scripts/verify-ecosystem-apis.sh 验收。
#
# 用法：
#   POCKET_AUTH_PASS='<dev 旁路口令>' POCKET_LLM_GATEWAY_API_KEY='<网关 sk- key>' \
#     scripts/start-pocketd-local-stack.sh
#
# ── 为什么密钥要「发现」而不是写死 ──────────────────────────────
# 2026-12-04 实测：backend/.env.test 里的 POCKET_ACC_CONTROL_SECRET 与运行中的
# acc-go 实际密钥（AUTH_TOKEN_SECRET）不一致 ⇒ 全部 401；而内联在命令行里传
# 密钥又会因 shell 展开变成空值 ⇒ pocketd 启动日志显示 "not configured"。
# 所以这里一律从进程环境现取，不在任何文件里保存上游密钥。
#
# ── 本机装置默认值（2026-12-05 实测，换环境用环境变量覆盖）──────────
#   ACC        http://127.0.0.1:4101   密钥 = acc-go 进程的 AUTH_TOKEN_SECRET
#   Companion  http://127.0.0.1:12110  密钥 = agent-companion 进程的 AC_API_SECRET
#   Memora     http://127.0.0.1:12130  密钥 = memora 进程的 JWT_SECRET
#              ⚠ 12113 被同机的 gateway-e2e 占用，不是 Memora。
#              project=proj-default-001、user=admin：Memora 按 projects.owner 校验
#              归属，principal 必须是该项目 owner（RLS 下 SELECT ... FROM projects 可核对）。
#              issuer=memora：Memora 配了 MEMORA_V2_JWT_ISSUER=memora，pocketd 默认的
#              pocketd 会被 V2 notebook 通道一律 401。
#   LLM 网关   http://127.0.0.1:18781  本地实例只提供本机模型（qwen/whisper/tts），
#              首选模型列表需与网关实际模型一致，否则设备端默认对话会 503。
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR/backend"

die() { echo "  ❌ $*" >&2; exit 2; }
have() { [[ -n "${1:-}" ]]; }

# ── 必填（只从环境读，无默认值）────────────────────────────────
have "${POCKET_AUTH_PASS:-}" || die "需要 POCKET_AUTH_PASS（dev 旁路登录口令）"
have "${POCKET_LLM_GATEWAY_API_KEY:-}" || die "需要 POCKET_LLM_GATEWAY_API_KEY（本地网关签发的 sk- key）"

# ── 从进程环境发现上游密钥 ────────────────────────────────────
env_of_pid() { # $1=pid $2=变量名 → 只取以 "名字=" 开头的那一段（密钥值不含空格）
  [[ -n "${1:-}" ]] || return 0
  ps eww -p "$1" -o command= 2>/dev/null | tr ' ' '\n' \
    | awk -v k="$2=" 'index($0, k) == 1 { print substr($0, length(k) + 1); exit }'
}
pid_of() { pgrep -f "$1" 2>/dev/null | head -1 || true; }

ACC_PID="${ACC_PID:-$(pid_of "${ACC_PROCESS_PATTERN:-acc-go-host/bin/acc-go}")}"
MEMORA_PID="${MEMORA_PID:-$(pid_of "${MEMORA_PROCESS_PATTERN:-memora-rebuilt}")}"
COMPANION_PID="${COMPANION_PID:-$(pid_of "${COMPANION_PROCESS_PATTERN:-agent-companion/.bin/agent-companion}")}"

ACC_SECRET="${POCKET_ACC_CONTROL_SECRET:-$(env_of_pid "$ACC_PID" AUTH_TOKEN_SECRET)}"
COMPANION_SECRET="${POCKET_COMPANION_SECRET:-$(env_of_pid "$COMPANION_PID" AC_API_SECRET)}"
MEMORA_SECRET="${POCKET_MEMORA_JWT_SECRET:-$(env_of_pid "$MEMORA_PID" JWT_SECRET)}"

# 只输出长度。密钥值本身不进任何输出/日志。
ACC_SECRET_LEN=${#ACC_SECRET}
COMPANION_SECRET_LEN=${#COMPANION_SECRET}
MEMORA_SECRET_LEN=${#MEMORA_SECRET}
echo "上游密钥发现（只打印长度）："
echo "  acc-go          pid=${ACC_PID:-未找到}   AUTH_TOKEN_SECRET 长度=${ACC_SECRET_LEN}"
echo "  agent-companion pid=${COMPANION_PID:-未找到}   AC_API_SECRET     长度=${COMPANION_SECRET_LEN}"
echo "  memora          pid=${MEMORA_PID:-未找到}   JWT_SECRET        长度=${MEMORA_SECRET_LEN}"

# ── pocketd 本体 ─────────────────────────────────────────────
export POCKET_DEV_AUTH=true
export POCKET_AUTH_LEGACY_ONLY=true
# 与 backend/start-dev.sh 用同一把 dev JWT 密钥：两个脚本可以互换重启，设置页里
# 加密保存的网关 key（gateway_config.api_key_encrypted）也是用它派生的。
export POCKET_JWT_SECRET="${POCKET_JWT_SECRET:-test-secret-key-for-phase7-validation}"
export POCKET_HTTP_PORT="${POCKET_HTTP_PORT:-8088}"
export POCKET_DB_PATH="${POCKET_DB_PATH:-./data/pocket.sqlite}"
export POCKET_AUTH_USER="${POCKET_AUTH_USER:-admin}"
export POCKET_AUTH_PASS

# ── ACC 运行时（HS256 服务 JWT）───────────────────────────────
if have "${POCKET_ACC_RUNTIME_URL-http://127.0.0.1:4101}"; then
  have "$ACC_SECRET" || die "发现不到 acc-go 的 AUTH_TOKEN_SECRET（进程不在？或用 POCKET_ACC_CONTROL_SECRET 直接给）"
  export POCKET_ACC_RUNTIME_URL="${POCKET_ACC_RUNTIME_URL:-http://127.0.0.1:4101}"
  export POCKET_ACC_CONTROL_SECRET="$ACC_SECRET"
  export POCKET_ACC_RUNTIME_TENANT_ID="${POCKET_ACC_RUNTIME_TENANT_ID:-tenant-a}"
fi

# ── Companion 读面（静态 Bearer）─────────────────────────────
if have "${POCKET_COMPANION_URL-http://127.0.0.1:12110}"; then
  have "$COMPANION_SECRET" || die "发现不到 agent-companion 的 AC_API_SECRET（或用 POCKET_COMPANION_SECRET 直接给）"
  export POCKET_COMPANION_URL="${POCKET_COMPANION_URL:-http://127.0.0.1:12110}"
  export POCKET_COMPANION_SECRET="$COMPANION_SECRET"
fi

# ── Memora（旧通道 legacy claims + V2 notebook service JWT）────
if have "${POCKET_MEMORA_BASE_URL-http://127.0.0.1:12130}"; then
  have "$MEMORA_SECRET" || die "发现不到 memora 的 JWT_SECRET（或用 POCKET_MEMORA_JWT_SECRET 直接给）"
  export POCKET_MEMORA_BASE_URL="${POCKET_MEMORA_BASE_URL:-http://127.0.0.1:12130}"
  export POCKET_MEMORA_JWT_SECRET="$MEMORA_SECRET"
  export POCKET_MEMORA_TENANT_ID="${POCKET_MEMORA_TENANT_ID:-default}"
  export POCKET_MEMORA_PROJECT_ID="${POCKET_MEMORA_PROJECT_ID:-proj-default-001}"
  export POCKET_MEMORA_USER_ID="${POCKET_MEMORA_USER_ID:-admin}"
  export POCKET_MEMORA_V2_JWT_ISSUER="${POCKET_MEMORA_V2_JWT_ISSUER:-memora}"
  export POCKET_MEMORA_V2_JWT_AUDIENCE="${POCKET_MEMORA_V2_JWT_AUDIENCE:-memora-api}"
  export POCKET_MEMORA_V2_JWT_SCOPE="${POCKET_MEMORA_V2_JWT_SCOPE:-notebook.read notebook.write}"
fi

# ── LLM 网关 ─────────────────────────────────────────────────
export POCKET_LLM_GATEWAY_URL="${POCKET_LLM_GATEWAY_URL:-http://127.0.0.1:18781}"
export POCKET_LLM_GATEWAY_API_KEY

# 只停监听本端口的实例（同机可能还有姊妹仓库的 pocketd，不能按进程名全杀）。
OLD_PIDS="$(lsof -nP -tiTCP:"$POCKET_HTTP_PORT" -sTCP:LISTEN 2>/dev/null || true)"
if [[ -n "$OLD_PIDS" ]]; then
  echo "停止监听 :$POCKET_HTTP_PORT 的 pocketd（PID: $(echo "$OLD_PIDS" | tr '\n' ' ')）"
  kill $OLD_PIDS 2>/dev/null || true
  sleep 1
fi

# 注意：macOS 自带 bash 3.2 会把紧跟变量名的全角字符并入变量名，
# 变量后面是中文/全角标点时必须写成 ${VAR}。
LOG_FILE="${POCKET_LOG_FILE:-/tmp/pocketd-local-stack.log}"
[[ -x ./pocketd ]] || die "backend/pocketd 不存在或不可执行：先 go build -o pocketd ./cmd/pocketd"
nohup ./pocketd >> "${LOG_FILE}" 2>&1 &
POCKETD_PID=$!
echo "pocketd 已启动（PID ${POCKETD_PID}，日志 ${LOG_FILE}）"

for _ in $(seq 1 20); do
  if curl -s -m 2 -o /dev/null "http://127.0.0.1:${POCKET_HTTP_PORT}/healthz"; then break; fi
  sleep 0.5
done
curl -s -m 3 "http://127.0.0.1:${POCKET_HTTP_PORT}/healthz" >/dev/null || die "pocketd 没有在预期时间内就绪，看 ${LOG_FILE}"

echo "接线日志："
grep -oE '"msg":"(ACC runtime client: [^"]*|Companion client: [^"]*|LLM gateway store[^"]*)"' "${LOG_FILE}" | tail -3 | sed -E 's/"msg":"(.*)"/  \1/' || true
echo
echo "验收：POCKET_AUTH_PASS=… scripts/verify-ecosystem-apis.sh   （Memora 必须 v2.ok=true）"
