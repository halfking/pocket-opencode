#!/usr/bin/env bash
# OpenPocket 生态 API 验证：经 pocketd 逐项验证 认证 / ACC / Companion / Memora / LLM 网关。
#
# 用法：
#   POCKET_AUTH_USER=admin POCKET_AUTH_PASS='<dev 旁路口令>' scripts/verify-ecosystem-apis.sh
#
# 环境变量（除口令外均有本机默认）：
#   POCKET_API_BASE              pocketd 地址（默认 http://127.0.0.1:8088）
#   POCKET_VERIFY_MODEL          对话验证用的模型；留空 = 网关模型表里第一个对话模型
#   POCKET_VERIFY_SKIP_CHAT=1    跳过真实推理（只验连通与鉴权，不消耗 token）
#   POCKET_VERIFY_SKIP_AUTO=1    跳过「不指定模型」的默认对话路径检查
#   POCKET_AUTH_MODE=sso-direct  登录走 /api/auth/sso/direct-login（Casdoor 生产面，
#                                 本地凭据面已退役）；默认 password = /api/auth/login
#   POCKET_AUTH_TOKEN            已有 JWT 时直接用，跳过登录（此时不需要 PASS）
#
# 判定口径（2026-12-05 审计后重写，旧版作废）：
#   - 只看 HTTP 200 不算通过：Memora 必须 reachable=true **且** v2.ok=true；对话必须
#     拿到内容；流式必须收到 done=true；ACC 各面必须 200 且带 source。
#   - 任何一项 FAIL ⇒ 退出码 1。旧版把上游 401 记成「✅ 在线」且失败不改退出码，
#     2026-12-04 的「全绿」结论就是这么来的。
#   - 口令只从环境变量读，脚本里没有默认值；输出不回显 token/口令。
#   - 本脚本只验证 pocketd **这一侧**的接线；pocketd 二进制是否为当前源码构建，
#     请自行用 `ls -la backend/pocketd` 与 `git log -1 -- backend` 核对。
set -euo pipefail

if [[ -z "${POCKET_AUTH_PASS:-}" && -z "${POCKET_AUTH_TOKEN:-}" ]]; then
  echo "需要 POCKET_AUTH_PASS（登录口令）或 POCKET_AUTH_TOKEN（现成 JWT），不提供内置默认值" >&2
  exit 2
fi

POCKET_API_BASE="${POCKET_API_BASE:-http://127.0.0.1:8088}" \
POCKET_AUTH_USER="${POCKET_AUTH_USER:-admin}" \
POCKET_VERIFY_MODEL="${POCKET_VERIFY_MODEL:-}" \
POCKET_VERIFY_SKIP_CHAT="${POCKET_VERIFY_SKIP_CHAT:-0}" \
POCKET_VERIFY_SKIP_AUTO="${POCKET_VERIFY_SKIP_AUTO:-0}" \
POCKET_AUTH_MODE="${POCKET_AUTH_MODE:-password}" \
POCKET_AUTH_TOKEN="${POCKET_AUTH_TOKEN:-}" \
python3 - <<'PY'
import http.client, json, os, re, sys, time, urllib.error, urllib.parse, urllib.request

BASE = os.environ["POCKET_API_BASE"].rstrip("/")
USER, PASS = os.environ["POCKET_AUTH_USER"], os.environ["POCKET_AUTH_PASS"]
WANT_MODEL = os.environ["POCKET_VERIFY_MODEL"].strip()
SKIP_CHAT, SKIP_AUTO = os.environ["POCKET_VERIFY_SKIP_CHAT"] == "1", os.environ["POCKET_VERIFY_SKIP_AUTO"] == "1"
TOKEN = ""
results = []  # (id, 状态, 说明)


def call(method, path, body=None, timeout=20):
    h = {"Authorization": "Bearer " + TOKEN} if TOKEN else {}
    data = None
    if body is not None:
        data = json.dumps(body).encode()
        h["Content-Type"] = "application/json"
    req = urllib.request.Request(BASE + path, data=data, headers=h, method=method)
    try:
        resp = urllib.request.urlopen(req, timeout=timeout)
        return resp.status, resp.read().decode(errors="replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode(errors="replace")


def record(cid, ok, note, warn=False):
    state = "PASS" if ok else ("WARN" if warn else "FAIL")
    results.append((cid, state, note))


def brief(text, n=110):
    return re.sub(r"\s+", " ", str(text))[:n]


# ── 1. 健康与认证 ─────────────────────────────────────────────
code, body = call("GET", "/healthz", timeout=8)
record("healthz", code == 200, f"HTTP {code} {brief(body, 40)}")

def pick_token(body):
    try:
        parsed = json.loads(body)
    except Exception:  # noqa: BLE001
        return ""
    return parsed.get("token") or (parsed.get("data") or {}).get("token") or ""


# 认证方式：本地 dev 旁路走 /api/auth/login；切了 Casdoor 的生产面（211）本地凭据面
# 已退役（410），用 App 同款的 /api/auth/sso/direct-login（POCKET_AUTH_MODE=sso-direct）；
# 已有 JWT 时直接给 POCKET_AUTH_TOKEN。
MODE = os.environ.get("POCKET_AUTH_MODE", "password").strip().lower()
TOKEN = os.environ.get("POCKET_AUTH_TOKEN", "").strip()
if TOKEN:
    record("auth", True, f"使用 POCKET_AUTH_TOKEN（长度 {len(TOKEN)}）")
else:
    path = "/api/auth/sso/direct-login" if MODE == "sso-direct" else "/api/auth/login"
    code, body = call("POST", path, {"username": USER, "password": PASS})
    TOKEN = pick_token(body)
    record(path, bool(TOKEN), f"HTTP {code}  token 长度 {len(TOKEN)}" if TOKEN else f"HTTP {code} {brief(body)}")


def finish():
    width = max(len(r[0]) for r in results) if results else 10
    fails = sum(1 for r in results if r[1] == "FAIL")
    warns = sum(1 for r in results if r[1] == "WARN")
    print(f"\n{'检查项':<{width + 2}} 结果  说明")
    for cid, state, note in results:
        print(f"{cid:<{width + 2}} {state:<5} {note}")
    print(f"\n合计 {len(results)} 项：PASS {len(results) - fails - warns}  WARN {warns}  FAIL {fails}")
    print(f"目标：{BASE}")
    sys.exit(1 if fails else 0)


if not TOKEN:
    finish()

code, body = call("GET", "/api/auth/me")
record("auth/me", code == 200, f"HTTP {code} {brief(body, 70)}")

# ── 2. ACC 运行时 / Companion 读面 ───────────────────────────
# approvals 走 companion 审批读面，契约里没有 source 字段（只有 status 过滤），只验列表键。
for path, key, needs_source in [
    ("/api/acc/agents", "agents", True),
    ("/api/acc/tasks", "tasks", True),
    ("/api/acc/projects", "projects", True),
    ("/api/acc/approvals", "approvals", False),
    ("/api/acc/runs", "runs", True),
]:
    code, body = call("GET", path, timeout=25)
    note, ok = f"HTTP {code}", code == 200
    if ok:
        try:
            d = json.loads(body)
            note += f"  source={d.get('source')}  count={d.get('count')}"
            ok = isinstance(d.get(key), list) and (bool(d.get("source")) or not needs_source)
        except Exception:  # noqa: BLE001
            ok = False
            note += "  响应不是 JSON"
    else:
        note += "  " + brief(body, 90)
    record(path, ok, note)

code, body = call("GET", "/api/acc/sessions", timeout=25)
if code == 503 and "MCP" in body:
    record("/api/acc/sessions", False, "未配置 ACC MCP 客户端（POCKET_MCP_*）——会话面不可用", warn=True)
else:
    record("/api/acc/sessions", code == 200, f"HTTP {code} {brief(body, 80)}")

# ── 3. Memora：旧通道 + V2 notebook 通道 ─────────────────────
code, body = call("GET", "/api/memora/status", timeout=25)
try:
    st = json.loads(body)
except Exception:  # noqa: BLE001
    st = {}
reachable = st.get("reachable") is True
v2 = st.get("v2")
if code == 200 and reachable and isinstance(v2, dict) and v2.get("ok") is True:
    record("memora/status", True, "reachable=true  v2.ok=true")
elif code == 200 and reachable and not isinstance(v2, dict):
    record("memora/status", False, "reachable=true，但响应没有 v2 字段（后端早于 2026-12-05 的修复，V2 通道健康未知）", warn=True)
else:
    why = st.get("error") or (v2 or {}).get("error") or brief(body, 100)
    hint = st.get("hint") or (v2 or {}).get("hint") or ""
    record("memora/status", False, f"HTTP {code} reachable={reachable} v2={brief(v2, 60) if v2 is not None else None}  {brief(why, 130)}" + (f"  ← {hint}" if hint else ""))

q = urllib.parse.urlencode({"q": "a", "limit": 1})
code, body = call("GET", f"/api/memora/notes/search?{q}", timeout=25)
record("memora/notes/search", code == 200, f"HTTP {code} {brief(body, 90)}")

# ── 4. LLM 网关 ──────────────────────────────────────────────
code, body = call("GET", "/api/llm/models", timeout=25)
models = []
try:
    models = json.loads(body).get("models") or []
except Exception:  # noqa: BLE001
    pass
record("llm/models", code == 200 and bool(models), f"HTTP {code}  {len(models)} 个模型: {', '.join(models[:6])}{'…' if len(models) > 6 else ''}")

chat_models = [m for m in models if not re.search(r"embed|tts|whisper|asr|speech|audio", m, re.I)]
model = WANT_MODEL or (chat_models[0] if chat_models else "")
if SKIP_CHAT:
    record("llm/chat", True, "已跳过（POCKET_VERIFY_SKIP_CHAT=1）", warn=True)
elif not model:
    record("llm/chat", False, "模型表里没有对话模型")
else:
    t0 = time.time()
    code, body = call("POST", "/api/llm/chat", {"model": model, "messages": [{"role": "user", "content": "回复两个字：成功"}]}, timeout=90)
    content = ""
    try:
        content = json.loads(body).get("content", "")
    except Exception:  # noqa: BLE001
        pass
    record("llm/chat", code == 200 and bool(str(content).strip()), f"model={model} HTTP {code} {round(time.time() - t0, 1)}s → {brief(content or body, 70)}")

    # 流式：读 SSE 直到 done=true（最多 60s）
    done, text_out, status = False, "", None
    try:
        u = urllib.parse.urlsplit(BASE)
        # ⚠️ 目标是 https 时必须用 HTTPSConnection：HTTPConnection(u.hostname, 443) 会以
        #    明文 HTTP 打 TLS 端口，nginx 的 301 跳转会被误判为 FAIL（实测踩过）。
        conn = (http.client.HTTPSConnection if u.scheme == "https" else http.client.HTTPConnection)(u.hostname, u.port or (443 if u.scheme == "https" else 80), timeout=60)
        payload = json.dumps({"model": model, "messages": [{"role": "user", "content": "说OK"}]}).encode()
        conn.request("POST", "/api/llm/stream", body=payload, headers={"Authorization": "Bearer " + TOKEN, "Content-Type": "application/json"})
        resp = conn.getresponse()
        status = resp.status
        deadline = time.time() + 60
        while time.time() < deadline:
            line = resp.readline()
            if not line:
                break
            line = line.decode(errors="replace").strip()
            if not line.startswith("data:"):
                continue
            try:
                ev = json.loads(line[5:].strip())
            except Exception:  # noqa: BLE001
                continue
            if ev.get("error"):
                text_out = brief(ev["error"], 100)
                break
            text_out += ev.get("content", "")
            if ev.get("done"):
                done = True
                break
        conn.close()
    except Exception as e:  # noqa: BLE001
        text_out = f"{type(e).__name__}: {e}"
    record("llm/stream", status == 200 and done, f"model={model} HTTP {status} done={done} 输出={brief(text_out, 40)!r}")

    if not SKIP_AUTO:
        # 设备端不选模型时走的就是这条路径（auto → 首选模型列表第一个）。
        code, body = call("POST", "/api/llm/chat", {"messages": [{"role": "user", "content": "回复两个字：成功"}]}, timeout=90)
        content = ""
        try:
            content = json.loads(body).get("content", "")
        except Exception:  # noqa: BLE001
            pass
        record("llm/chat(auto)", code == 200 and bool(str(content).strip()), f"HTTP {code} {brief(content or body, 120)}", warn=True)

finish()
PY
