#!/usr/bin/env bash
# Align pocketd's Memora wiring in the 211 platform Compose stack with what the
# running Memora actually enforces.
#
# 2026-12-05 审计实测（211）：pocketd 的三项 Memora 配置全不对，两条通道全被拒——
#   POCKET_MEMORA_JWT_SECRET      ≠ memora 的 JWT_SECRET         ⇒ 旧通道 401 invalid token
#   POCKET_MEMORA_V2_JWT_ISSUER   ≠ memora 的 MEMORA_V2_JWT_ISSUER ⇒ V2 notebook 通道 401
#   POCKET_MEMORA_PROJECT_ID      指向不存在的项目 / 非 pocketd 所有 ⇒ V2 通道 403
# 而当时的「已连接」结论只看了启动日志，没发过一次真实请求。
#
# 本脚本做的事（都在 211 主机上，密钥值不回显，只打印 8 位 sha256 指纹）：
#   1. 以 memora 容器**实际加载**的 JWT_SECRET / MEMORA_V2_JWT_ISSUER 为准；
#   2. 用这组值签出 pocketd 同款的两种 JWT，直接打 memora 验证（只读）；
#   3. --apply：给 POCKET_MEMORA_USER_ID 建一个专用项目（已存在则沿用）→ V2 实测 200
#      之后才改 compose 里 pocketd 服务块的那几行（先备份）→ compose config 校验；
#   4. 不重启任何容器：新值要等 pocketd 重建才生效——用 deploy-211.sh --backend-only
#      （候选阶段会拿新值再验一遍）或手工 `docker compose up -d --no-deps --force-recreate
#      opencode_pocket_pocketd`。
#
# 用法：
#   fix-211-memora-wiring.sh                 # 只报告 + 只读探测
#   fix-211-memora-wiring.sh --apply         # 建项目 + 改 compose
#   POCKET_MEMORA_PROJECT_ID=<id> fix-211-memora-wiring.sh --apply
set -euo pipefail

HOST="${OPENPOCKET_SSH_HOST:-211}"
REMOTE_DIR="${OPENPOCKET_REMOTE_DIR:-/opt/kaixuan/stacks/platform}"
COMPOSE_FILE="${REMOTE_DIR}/docker-compose.platform.yml"
PROJECT="kaixuan-platform"
SERVICE="opencode_pocket_pocketd"
MEMORA_CONTAINER="${OPENPOCKET_MEMORA_CONTAINER:-memora-server}"
POCKET_PROJECT_ID="${POCKET_MEMORA_PROJECT_ID:-openpocket}"
APPLY=false

while [[ $# -gt 0 ]]; do
  case "$1" in
    --apply) APPLY=true; shift ;;
    --dry-run) APPLY=false; shift ;;
    --project) POCKET_PROJECT_ID="$2"; shift 2 ;;
    --help)
      printf 'Usage: %s [--apply|--dry-run] [--project <memora project id>]\n' "$0"
      printf 'Default is dry-run (report + read-only probes). --apply creates the dedicated\n'
      printf 'Memora project and rewrites the pocketd Memora keys in the 211 compose file.\n'
      exit 0 ;;
    *) printf 'Unknown argument: %s\n' "$1" >&2; exit 2 ;;
  esac
done

ssh "$HOST" "PROJECT='$PROJECT' COMPOSE_FILE='$COMPOSE_FILE' SERVICE='$SERVICE' \
  MEMORA_CONTAINER='$MEMORA_CONTAINER' APPLY='$APPLY' NEW_PROJECT_ID='$POCKET_PROJECT_ID' python3 -" <<'PY'
import base64, hashlib, hmac, json, os, re, shutil, subprocess, sys, time
import urllib.error, urllib.request

PROJECT = os.environ["PROJECT"]
COMPOSE = os.environ["COMPOSE_FILE"]
SERVICE = os.environ["SERVICE"]
MEMORA_C = os.environ["MEMORA_CONTAINER"]
APPLY = os.environ["APPLY"] == "true"
NEW_PROJECT_ID = os.environ["NEW_PROJECT_ID"]


def fail(msg):
    sys.exit("❌ " + msg)


def run(args):
    return subprocess.run(args, capture_output=True, text=True)


def container_env(name):
    r = run(["docker", "inspect", name, "--format", "{{range .Config.Env}}{{println .}}{{end}}"])
    if r.returncode:
        fail("读不到容器 %s 的环境：%s" % (name, r.stderr.strip()[:200]))
    return dict(l.split("=", 1) for l in r.stdout.splitlines() if "=" in l)


def service_env():
    r = run(["docker", "compose", "-p", PROJECT, "-f", COMPOSE, "config", "--format", "json"])
    if r.returncode:
        fail("compose config 失败：" + r.stderr.strip()[:300])
    return (json.loads(r.stdout)["services"].get(SERVICE) or {}).get("environment") or {}


def fp(value):
    return hashlib.sha256(value.encode()).hexdigest()[:8] if value else "(空)"


memora = container_env(MEMORA_C)
cur = service_env()
get = lambda key, default="": str(cur.get(key) or default)  # noqa: E731
want_secret = memora.get("JWT_SECRET", "")
want_issuer = (memora.get("MEMORA_V2_JWT_ISSUER") or "").strip()
base = get("POCKET_MEMORA_BASE_URL").rstrip("/")
tenant, user = get("POCKET_MEMORA_TENANT_ID", "default"), get("POCKET_MEMORA_USER_ID")
audience, scope = get("POCKET_MEMORA_V2_JWT_AUDIENCE"), get("POCKET_MEMORA_V2_JWT_SCOPE")
if not want_secret:
    fail("%s 容器没有 JWT_SECRET" % MEMORA_C)
if not base or not user:
    fail("pocketd 缺 POCKET_MEMORA_BASE_URL / POCKET_MEMORA_USER_ID")

print("memora 实际加载：JWT_SECRET 指纹 %s（%d 字节）  issuer=%s  audience=%s" % (
    fp(want_secret), len(want_secret), want_issuer or "(未配)", memora.get("MEMORA_V2_JWT_AUDIENCE") or "(未配)"))
print("pocketd 当前：  secret 指纹 %s  issuer=%s  project=%s  tenant=%s  user=%s" % (
    fp(get("POCKET_MEMORA_JWT_SECRET")), get("POCKET_MEMORA_V2_JWT_ISSUER"),
    get("POCKET_MEMORA_PROJECT_ID"), tenant, user))
print("目标：          secret 指纹 %s  issuer=%s  project=%s" % (
    fp(want_secret), want_issuer or "(memora 未配 issuer，保持不变)", NEW_PROJECT_ID))


def b64(raw):
    return base64.urlsafe_b64encode(raw).rstrip(b"=").decode()


def sign(claims):
    # 与 backend/internal/memora/client.go 的两种 claims 同形。
    head = b64(json.dumps({"alg": "HS256", "typ": "JWT"}, separators=(",", ":")).encode())
    body = b64(json.dumps(claims, separators=(",", ":")).encode())
    sig = b64(hmac.new(want_secret.encode(), ("%s.%s" % (head, body)).encode(), hashlib.sha256).digest())
    return "%s.%s.%s" % (head, body, sig)


def call(method, path, token, body=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(base + path, data=data, method=method, headers={
        "Authorization": "Bearer " + token, "X-Tenant-Id": tenant,
        "X-Project-ID": NEW_PROJECT_ID, "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            return resp.status, resp.read().decode(errors="replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode(errors="replace")
    except Exception as e:  # noqa: BLE001
        return 0, "%s: %s" % (type(e).__name__, e)


now = int(time.time())
legacy = sign({"sub": "pocketd", "user_id": user, "tenant_id": tenant, "project_id": NEW_PROJECT_ID,
               "iat": now, "exp": now + 600})
v2_issuer = want_issuer or get("POCKET_MEMORA_V2_JWT_ISSUER")
v2 = sign({"iss": v2_issuer, "sub": user, "aud": audience, "user_id": user, "tenant_id": tenant,
           "scope": scope, "iat": now, "exp": now + 600})
ok = lambda c: "✅" if c == 200 else "❌"  # noqa: E731

code, text = call("GET", "/api/health", legacy)
print("用新密钥打旧通道  GET /api/health             → HTTP %s %s" % (code, ok(code)))
code, text = call("GET", "/api/v2/notebook/notes?limit=1", v2)
print("用新值打 V2 通道   GET /api/v2/notebook/notes → HTTP %s %s %s" % (
    code, ok(code), "" if code == 200 else text[:120].strip()))

REPL = {"POCKET_MEMORA_JWT_SECRET": want_secret, "POCKET_MEMORA_PROJECT_ID": NEW_PROJECT_ID}
if want_issuer:
    REPL["POCKET_MEMORA_V2_JWT_ISSUER"] = want_issuer
todo = [k for k, v in REPL.items() if get(k) != v]
print("compose 需要改的键：%s" % (", ".join(todo) if todo else "无（已一致）"))
if not APPLY:
    print("（dry-run，未做任何修改；加 --apply 执行）")
    sys.exit(0)

# ── --apply：先建项目，实测通了才动 compose ─────────────────────
code, text = call("POST", "/api/projects", legacy, {
    "project_id": NEW_PROJECT_ID, "name": "OpenPocket",
    "description": "OpenPocket (pocketd) 专用项目", "source_type": "openpocket"})
if code == 200:
    print("已创建 memora 项目 %s（owner=%s，tenant=%s）" % (NEW_PROJECT_ID, user, tenant))
elif code == 409:
    print("memora 项目 %s 已存在，沿用" % NEW_PROJECT_ID)
else:
    fail("建项目失败 HTTP %s：%s（compose 未改动）" % (code, text[:200]))

code, text = call("GET", "/api/v2/notebook/notes?limit=1", v2)
if code != 200:
    fail("项目就绪后 V2 通道仍不通（HTTP %s：%s）——compose 未改动" % (code, text[:160]))
print("V2 通道实测 200 ✅")

if todo:
    backup = "%s.bak-memora-wiring-%s" % (COMPOSE, time.strftime("%Y%m%d-%H%M%S"))
    shutil.copy2(COMPOSE, backup)
    with open(COMPOSE, encoding="utf-8") as f:
        lines = f.read().split("\n")
    start = next((i for i, l in enumerate(lines) if l.rstrip() == "  %s:" % SERVICE), None)
    if start is None:
        fail("compose 里找不到服务块 %s（未改动）" % SERVICE)
    end = next((i for i in range(start + 1, len(lines)) if re.match(r"^ {0,2}\S", lines[i])), len(lines))

    def restore(reason):
        shutil.copy2(backup, COMPOSE)
        fail("%s——已恢复 %s" % (reason, os.path.basename(backup)))

    for key in todo:
        hits = [i for i in range(start + 1, end) if re.match(r"^\s+%s\s*:" % re.escape(key), lines[i])]
        if len(hits) != 1:
            restore("期望 %s 在 %s 块里恰好出现一次，实际 %d 次" % (key, SERVICE, len(hits)))
        m = re.match(r"^(\s+)%s\s*:\s*" % re.escape(key), lines[hits[0]])
        value = '"' + REPL[key].replace("\\", "\\\\").replace('"', '\\"') + '"'
        lines[hits[0]] = "%s%s: %s" % (m.group(1), key, value)

    st = os.stat(COMPOSE)
    tmp = COMPOSE + ".tmp-memora-wiring"
    with open(tmp, "w", encoding="utf-8") as f:
        f.write("\n".join(lines))
    shutil.copystat(COMPOSE, tmp)
    os.chown(tmp, st.st_uid, st.st_gid)
    os.replace(tmp, COMPOSE)

    if run(["docker", "compose", "-p", PROJECT, "-f", COMPOSE, "config", "-q"]).returncode:
        restore("改完后 compose config 校验失败")
    after = service_env()
    for key in todo:
        if str(after.get(key)) != REPL[key]:
            restore("改完重读，%s 仍不等于目标值" % key)
    print("compose 已更新：%s（备份 %s）" % (", ".join(todo), os.path.basename(backup)))

print("完成。新值在 pocketd 重建后生效：deploy-211.sh --backend-only")
PY
