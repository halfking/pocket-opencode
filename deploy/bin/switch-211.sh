#!/usr/bin/env bash
# =====================================================================
# switch-211.sh — 211 平台 compose 栈的「候选(绿)预检 → 切流(蓝→绿)」
#
# 在 211 主机上执行。通常由 deploy-211.sh 上传并以环境变量传参，也可手工跑：
#   RELEASE=<tag> SERVICES='opencode_pocket_pocketd' RUN_CANDIDATE=true \
#   VERIFY_B64="$(base64 < scripts/verify-ecosystem-apis.sh | tr -d '\n')" \
#   bash switch-211.sh
#
# ── 顺序与不变量 ────────────────────────────────────────────────
#   1. 新镜像事先以 opencode-pocket:release-<RELEASE>（前端 opencode-pocket-frontend:
#      release-<RELEASE>）load 到主机；本脚本**切流那一步**才把 :amd64 指过去。
#   2. 候选(绿)：新镜像 + compose 里 pocketd 的**生产环境**，但剔除会让它「像生产」
#      的键（GOACOS_* 服务注册、Postgres DSN、POCKET_MCP_*、POCKET_ACC_DISPATCH_*、
#      Casdoor），改用临时 sqlite + 随机口令的 dev 旁路，只绑 127.0.0.1 临时端口；
#      对它跑 scripts/verify-ecosystem-apis.sh 全量验收，任何 FAIL 即中止，跑完即删。
#      ⇒ 候选不通过时生产零改动（没有标签改指、没有容器重建）。
#   3. 切流(蓝→绿)：改指 :amd64 → `compose up -d --no-deps --force-recreate` 只重建
#      SERVICES 里的服务 → 健康门 + 镜像一致性；不过就回滚到切换前的镜像。
#   4. 切流前比对 compose 文件指纹：部署期间文件被改过 ⇒ 中止，不切。
#
# ── 边界（别把它当成零停机双活）─────────────────────────────────
#   - 端口固定的 compose 栈做不到真正的双活：切流那一下仍是一次容器重建（数秒）。
#   - 候选阶段验证不了「生产专属」配置校验：POCKET_ENV=production 强制 Postgres
#     （config.Validate），而候选不能连生产库。这部分由切换后的健康门兜底——新容器
#     起不来就回滚。
#   - 本脚本不改 compose 文件（生产凭据归运维所有）。
#
# 环境变量：
#   RELEASE（必填）        镜像 release 标签后缀
#   PROJECT                compose 项目名（默认 kaixuan-platform）
#   COMPOSE_FILE           compose 文件（默认 211 平台栈）
#   SERVICES               要切换的服务（默认 pocketd + frontend；只换后端时传
#                          'opencode_pocket_pocketd'——211 的 frontend 容器是有意停着的）
#   RUN_CANDIDATE          true|false（默认 true；跳过候选等于放弃切换前验证）
#   CANDIDATE_ONLY         true 时只跑候选，不切流（演练）
#   CANDIDATE_PORT         候选监听的 127.0.0.1 端口（默认 18090）
#   VERIFY_B64             scripts/verify-ecosystem-apis.sh 的 base64（跑候选时必填）
#   EXPECTED_REV           可选：要求镜像 OCI revision 标签等于它
#   BACKEND_HEALTH_URL     切流后探测地址（默认 http://127.0.0.1:8090/healthz）
#   FRONTEND_HEALTH_URL    同上（默认 http://127.0.0.1:4175/）
#   OPENPOCKET_VERIFY_SKIP_CHAT=1 / OPENPOCKET_VERIFY_SKIP_AUTO=1  透传给验收脚本
# =====================================================================
set -euo pipefail

: "${RELEASE:?RELEASE is required (image tag opencode-pocket:release-<RELEASE>)}"
PROJECT="${PROJECT:-kaixuan-platform}"
COMPOSE_FILE="${COMPOSE_FILE:-/opt/kaixuan/stacks/platform/docker-compose.platform.yml}"
SERVICES="${SERVICES:-opencode_pocket_pocketd opencode_pocket_frontend}"
RUN_CANDIDATE="${RUN_CANDIDATE:-true}"
CANDIDATE_ONLY="${CANDIDATE_ONLY:-false}"
CANDIDATE_PORT="${CANDIDATE_PORT:-18090}"
BACKEND_HEALTH_URL="${BACKEND_HEALTH_URL:-http://127.0.0.1:8090/healthz}"
FRONTEND_HEALTH_URL="${FRONTEND_HEALTH_URL:-http://127.0.0.1:4175/}"

command -v docker >/dev/null
command -v curl >/dev/null
command -v python3 >/dev/null
[[ -f "$COMPOSE_FILE" ]] || { echo "compose file not found: $COMPOSE_FILE" >&2; exit 1; }
COMPOSE_FILE="$(cd "$(dirname "$COMPOSE_FILE")" && pwd)/$(basename "$COMPOSE_FILE")"
cd "$(dirname "$COMPOSE_FILE")"

read -ra SERVICES <<< "${SERVICES}"
COMPOSE=(docker compose -p "$PROJECT" -f "$COMPOSE_FILE")
BACKEND_SVC=opencode_pocket_pocketd
FRONTEND_SVC=opencode_pocket_frontend
COMPOSE_SHA_BEFORE="$(sha256sum "$COMPOSE_FILE" 2>/dev/null || shasum -a 256 "$COMPOSE_FILE" | cut -d' ' -f1)"
COMPOSE_SHA_BEFORE="${COMPOSE_SHA_BEFORE%% *}"

has_service() { local s; for s in "${SERVICES[@]}"; do [[ "$s" == "$1" ]] && return 0; done; return 1; }
# 容器 id（含已停止的：211 的 frontend 是有意停着的，回滚锚点仍要取到它的镜像）。
cid_of() { "${COMPOSE[@]}" ps -qa "$1" 2>/dev/null | head -1; }

# 契约门禁：要切换的服务必须在运维的 compose 定义里。
for s in "${SERVICES[@]}"; do
  "${COMPOSE[@]}" config --services | grep -qx "$s" \
    || { echo "❌ $s 不在 $COMPOSE_FILE 里（服务契约变了？）" >&2; exit 1; }
done

# 回滚锚点取**现有容器**的镜像（不是 :amd64 标签——万一有人在用别的标签）。
# 同一 RELEASE 重跑时不覆盖：否则切换成功后再跑会把锚点刷成新镜像。
anchor() { # $1=compose 服务  $2=镜像仓库名
  local cid image
  if docker image inspect "$2:rollback-${RELEASE}" >/dev/null 2>&1; then return 0; fi
  cid="$(cid_of "$1")"
  if [[ -n "$cid" ]]; then image="$(docker inspect "$cid" --format '{{.Image}}')"; else image="$2:amd64"; fi
  docker tag "$image" "$2:rollback-${RELEASE}"
}
anchor "$BACKEND_SVC" opencode-pocket
if has_service "$FRONTEND_SVC"; then anchor "$FRONTEND_SVC" opencode-pocket-frontend; fi

docker image inspect "opencode-pocket:release-${RELEASE}" >/dev/null
if has_service "$FRONTEND_SVC"; then
  docker image inspect "opencode-pocket-frontend:release-${RELEASE}" >/dev/null
fi
if [[ -n "${EXPECTED_REV:-}" ]]; then
  got_rev="$(docker image inspect "opencode-pocket:release-${RELEASE}" \
    --format '{{index .Config.Labels "org.opencontainers.image.revision"}}')"
  [[ "$got_rev" == "$EXPECTED_REV" ]] \
    || { echo "❌ 镜像 revision=$got_rev，期望 $EXPECTED_REV（传错镜像了？）" >&2; exit 1; }
fi

rollback() {
  echo '❌ 部署校验失败：恢复到切换前的镜像并重建。' >&2
  docker tag "opencode-pocket:rollback-${RELEASE}" opencode-pocket:amd64
  if has_service "$FRONTEND_SVC"; then
    docker tag "opencode-pocket-frontend:rollback-${RELEASE}" opencode-pocket-frontend:amd64
  fi
  "${COMPOSE[@]}" up -d --no-deps --force-recreate "${SERVICES[@]}" || true
  exit 1
}

# 全部已切换服务 healthy ⇒ 退出 0；否则打印各服务状态并退出 1。
health_state() {
  python3 - "$PROJECT" "$COMPOSE_FILE" "${SERVICES[@]}" <<'PY'
import subprocess, sys
project, compose, services = sys.argv[1], sys.argv[2], sys.argv[3:]
out = []
for s in services:
    cid = subprocess.run(["docker", "compose", "-p", project, "-f", compose, "ps", "-q", s],
                         capture_output=True, text=True).stdout.split()
    state = "missing"
    if cid:
        state = subprocess.run(["docker", "inspect", cid[0], "--format", "{{.State.Health.Status}}"],
                               capture_output=True, text=True).stdout.strip() or "?"
    out.append("%s=%s" % (s, state))
print(" ".join(out))
sys.exit(0 if all(x.endswith("=healthy") for x in out) else 1)
PY
}

# ── 候选(绿) ───────────────────────────────────────────────────
if [[ "$RUN_CANDIDATE" == true ]]; then
  [[ -n "${VERIFY_B64:-}" ]] || { echo '跑候选必须提供 VERIFY_B64（验收脚本）' >&2; exit 1; }
  echo "== 候选(绿)：新镜像 + 生产环境（隔离），release-${RELEASE} =="
  umask 077
  CAND_DIR="$(mktemp -d "${TMPDIR:-/tmp}/openpocket-candidate.XXXXXX")"
  CAND='opencode-pocket-pocketd-candidate'
  cleanup_candidate() { docker rm -f "$CAND" >/dev/null 2>&1 || true; rm -rf "$CAND_DIR"; }
  trap cleanup_candidate EXIT

  "${COMPOSE[@]}" config --format json > "$CAND_DIR/config.json"
  python3 - "$CAND_DIR" "$BACKEND_SVC" <<'PY'
import json, os, shlex, sys

d, service = sys.argv[1], sys.argv[2]
cfg = json.load(open(os.path.join(d, "config.json")))
svc = cfg["services"][service]
env = svc.get("environment") or {}
if str(env.get("POCKET_DEV_AUTH", "")).lower() == "true":
    sys.exit("生产服务的 POCKET_DEV_AUTH=true —— 拒绝部署（dev 旁路绝不能开在生产）")
newline = sorted(k for k, v in env.items() if "\n" in str(v))
if newline:
    sys.exit("这些环境变量的值带换行，没法过 docker --env-file：" + ", ".join(newline))

# 剔除会让候选「像生产」的键：服务注册 / 共享库 / 任务派单与同步 / SSO。
DROP = ("GOACOS_", "POCKET_POSTGRES_DSN", "POCKET_PG_SCHEMA", "POCKET_MCP_",
        "POCKET_ACC_DISPATCH_", "POCKET_KXMEMORY_", "POCKET_CASDOOR_")
kept = {k: str(v) for k, v in env.items() if not k.startswith(DROP)}
# 候选不能连生产库 ⇒ 不能是 POCKET_ENV=production（config.Validate 强制 Postgres）。
# 代价是生产专属校验只能靠切换后的健康门兜底，见文件头「边界」。
kept.update(POCKET_ENV="development", POCKET_DEV_AUTH="true", POCKET_AUTH_LEGACY_ONLY="true",
            POCKET_EMAIL_FETCH_ENABLED="false")
dropped = sorted(k for k in env if k.startswith(DROP))
with open(os.path.join(d, "cand.env"), "w") as f:
    for k in sorted(kept):
        f.write("%s=%s\n" % (k, kept[k]))

nets = []
for key in (svc.get("networks") or {}):
    top = (cfg.get("networks") or {}).get(key) or {}
    nets.append(top.get("name") or key)
mounts = []
for v in svc.get("volumes") or []:
    target = v.get("target") if isinstance(v, dict) else str(v).split(":")[1]
    if target:
        mounts.append(target)
args = []
if svc.get("user"):
    args += ["--user", svc["user"]]
if svc.get("working_dir"):
    args += ["--workdir", svc["working_dir"]]
for host in (svc.get("extra_hosts") or []):
    args += ["--add-host", host]
cmd = svc.get("command") or []
if isinstance(cmd, str):
    cmd = shlex.split(cmd)
entry = svc.get("entrypoint") or []
if isinstance(entry, str):
    entry = shlex.split(entry)

def dump(name, lines):
    with open(os.path.join(d, name), "w") as f:
        f.write("".join(line + "\n" for line in lines))

dump("cand.args", args)
dump("cand.net", nets)
dump("cand.mounts", mounts)
dump("cand.entry", entry)
dump("cand.cmd", cmd)
print("  环境：%d 个键保留，剔除 %d 个（%s）" % (
    len(kept) - 4, len(dropped), ", ".join(dropped) or "无"))
print("  网络：%s" % (", ".join(nets) or "default"))
print("  临时挂载：%s" % (", ".join(mounts) or "无"))
if entry or cmd or args:
    print("  沿用服务的 entrypoint/command/user/extra_hosts")
PY

  # 候选的 dev 旁路口令每次随机生成，只写进 0600 的 env 文件，不回显。
  CAND_PASS="$(head -c 32 /dev/urandom | base64 | tr -d '/+=\n')"
  printf 'POCKET_AUTH_USER=candidate\nPOCKET_AUTH_PASS=%s\n' "$CAND_PASS" >> "$CAND_DIR/cand.env"
  printf '%s' "$VERIFY_B64" | base64 -d > "$CAND_DIR/verify.sh"
  # 按行读成数组（不依赖 mapfile：bash 3.2 也要能跑，方便本地演练）。
  CAND_PORT_IN="$(grep -E '^POCKET_HTTP_PORT=' "$CAND_DIR/cand.env" | tail -1 | cut -d= -f2-)"
  RUN=(docker run -d --name "$CAND" --label "openpocket.role=candidate"
       --env-file "$CAND_DIR/cand.env" -p "127.0.0.1:${CANDIDATE_PORT}:${CAND_PORT_IN:-8088}")
  n=0; while IFS= read -r line; do RUN+=("$line"); n=$((n + 1)); done < "$CAND_DIR/cand.args"
  while IFS= read -r line; do RUN+=(--tmpfs "${line}:rw,size=64m"); done < "$CAND_DIR/cand.mounts"
  ENTRY=(); while IFS= read -r line; do ENTRY+=("$line"); done < "$CAND_DIR/cand.entry"
  CMD=(); while IFS= read -r line; do CMD+=("$line"); done < "$CAND_DIR/cand.cmd"
  NETS=(); while IFS= read -r line; do NETS+=("$line"); done < "$CAND_DIR/cand.net"

  if ss -ltn 2>/dev/null | awk '{print $4}' | grep -qE "[:.]${CANDIDATE_PORT}\$"; then
    echo "❌ 候选端口 ${CANDIDATE_PORT} 被占用，换 CANDIDATE_PORT" >&2; exit 1
  fi

  if [[ ${#ENTRY[@]} -gt 0 ]]; then RUN+=(--entrypoint "${ENTRY[0]}"); fi
  # docker run 只认一个 --network：先挂第一个，其余起来后 connect。
  RUN+=(--network "${NETS[0]:-bridge}" "opencode-pocket:release-${RELEASE}")
  i=1; while [[ $i -lt ${#ENTRY[@]} ]]; do RUN+=("${ENTRY[$i]}"); i=$((i + 1)); done
  i=0; while [[ $i -lt ${#CMD[@]} ]]; do RUN+=("${CMD[$i]}"); i=$((i + 1)); done
  "${RUN[@]}" >/dev/null
  i=1; while [[ $i -lt ${#NETS[@]} ]]; do docker network connect "${NETS[$i]}" "$CAND"; i=$((i + 1)); done

  CAND_URL="http://127.0.0.1:${CANDIDATE_PORT}"
  for _ in $(seq 1 40); do
    if curl -fsS --max-time 3 "${CAND_URL}/healthz" >/dev/null 2>&1; then break; fi
    if [[ "$(docker inspect "$CAND" --format '{{.State.Running}}')" != true ]]; then
      echo '❌ 候选容器启动即退出：' >&2; docker logs "$CAND" --tail 60 >&2 || true; exit 1
    fi
    sleep 1.5
  done
  curl -fsS --max-time 3 "${CAND_URL}/healthz" >/dev/null \
    || { echo '❌ 候选 60s 内未就绪：' >&2; docker logs "$CAND" --tail 60 >&2 || true; exit 1; }
  echo "  候选已就绪：${CAND_URL}/healthz"

  echo "  接线日志（只取上游客户端初始化行）："
  docker logs "$CAND" 2>&1 \
    | grep -oE '"msg":"(ACC runtime client|Companion client|LLM gateway|Memora|memora)[^"]*"' \
    | sort -u | sed -E 's/"msg":"(.*)"/    \1/' || echo '    (没有匹配的接线日志行)'

  echo '  对候选跑全量验收（ACC / Companion / Memora / 网关）：'
  set +e
  POCKET_API_BASE="$CAND_URL" POCKET_AUTH_USER=candidate POCKET_AUTH_PASS="$CAND_PASS" \
    POCKET_VERIFY_SKIP_CHAT="${OPENPOCKET_VERIFY_SKIP_CHAT:-0}" \
    POCKET_VERIFY_SKIP_AUTO="${OPENPOCKET_VERIFY_SKIP_AUTO:-0}" \
    bash "$CAND_DIR/verify.sh"
  rc=$?
  set -e
  if [[ $rc -ne 0 ]]; then
    echo "❌ 候选验收未通过（exit=$rc）——生产未被改动。" >&2
    docker logs "$CAND" --tail 80 >&2 || true
    exit 1
  fi
  echo '== 候选(绿)验收通过 =='
  cleanup_candidate
  trap - EXIT
else
  echo '== 跳过候选(绿)：没有做任何切换前验证 =='
fi

[[ "$CANDIDATE_ONLY" == true ]] && { echo 'CANDIDATE_ONLY=true：只演练，未切流。'; exit 0; }

# ── 切流(蓝→绿) ───────────────────────────────────────────────
COMPOSE_SHA_NOW="$(sha256sum "$COMPOSE_FILE" 2>/dev/null || shasum -a 256 "$COMPOSE_FILE" | cut -d' ' -f1)"
if [[ "${COMPOSE_SHA_NOW%% *}" != "$COMPOSE_SHA_BEFORE" ]]; then
  echo '❌ compose 文件在本次部署期间被改动过——有人并发操作，中止切流（生产未改动）。' >&2
  exit 1
fi
# 只看本 compose 项目的容器（全机 grep 会把其他项目的容器都误报成并发操作）。
busy="$(docker compose -p "$PROJECT" -f "$COMPOSE_FILE" ps --format '{{.Name}}\t{{.RunningFor}}' \
  | grep -E $'\t(About a minute|[0-9]+ (second|minute)s?) ago' | cut -f1 | tr '\n' ' ' || true)"
if [[ -n "$busy" ]]; then
  echo "⚠️  本栈近几分钟有容器被启动/重建（可能有人并发操作）：${busy}" >&2
fi

docker tag "opencode-pocket:release-${RELEASE}" opencode-pocket:amd64
if has_service "$FRONTEND_SVC"; then
  docker tag "opencode-pocket-frontend:release-${RELEASE}" opencode-pocket-frontend:amd64
fi
"${COMPOSE[@]}" up -d --no-deps --force-recreate "${SERVICES[@]}" >/dev/null || rollback

state=''
for _ in $(seq 1 40); do
  if state="$(health_state)"; then break; fi
  if [[ "$state" == *unhealthy* || "$state" == *missing* ]]; then break; fi
  sleep 3
done
if ! state="$(health_state)"; then
  echo "❌ 健康门未通过：${state}" >&2
  docker logs "$(cid_of "$BACKEND_SVC")" --tail 40 >&2 || true
  if has_service "$FRONTEND_SVC"; then docker logs "$(cid_of "$FRONTEND_SVC")" --tail 20 >&2 || true; fi
  rollback
fi

# 跑着的必须就是候选验证过的那个镜像。
want="$(docker image inspect "opencode-pocket:release-${RELEASE}" --format '{{.Id}}')"
got="$(docker inspect "$(cid_of "$BACKEND_SVC")" --format '{{.Image}}')"
[[ "$got" == "$want" ]] || { echo "运行中的镜像 ${got} ≠ release-${RELEASE} ${want}" >&2; rollback; }

# 切换后的最终探活（经发布端口，含 nginx 形态）：失败同样回滚——
# 容器 healthcheck 全绿但发布面不通，对用户来说等于没切好。
curl -fsS --max-time 10 "$BACKEND_HEALTH_URL" || rollback
printf '\n'
if has_service "$FRONTEND_SVC"; then
  curl -fsS --max-time 10 "$FRONTEND_HEALTH_URL" >/dev/null || rollback
fi

docker inspect "$(cid_of "$BACKEND_SVC")" \
  --format 'backend  image={{.Config.Image}} id={{.Image}} health={{.State.Health.Status}} rev={{index .Config.Labels "org.opencontainers.image.revision"}}'
if has_service "$FRONTEND_SVC"; then
  docker inspect "$(cid_of "$FRONTEND_SVC")" \
    --format 'frontend image={{.Config.Image}} id={{.Image}} health={{.State.Health.Status}} rev={{index .Config.Labels "org.opencontainers.image.revision"}}'
fi
docker logs "$(cid_of "$BACKEND_SVC")" 2>&1 \
  | grep -E 'Postgres pool initialized|Postgres migration lock (acquired|released)' | tail -5 || true
echo "== 切换完成：release-${RELEASE}；回滚锚点 rollback-${RELEASE} =="
