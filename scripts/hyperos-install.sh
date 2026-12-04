#!/usr/bin/env bash
# HyperOS / MIUI「USB 安装提示」自动确认安装（Redmi 4c308e2e / HyperOS 实测，2026-12-05）
#
# 为什么需要它：开发者选项「USB 安装」打开后，每次 adb install 都会弹系统级确认框
#   「继续安装」(左)  /  「拒绝（10）」(右，10 秒倒计时，归零自动拒绝)
# adb install 会一直挂到倒计时结束，然后报
#   Failure [INSTALL_FAILED_USER_RESTRICTED: Install canceled by user]
# ——看起来像「MIUI 把安装锁死了」，其实只是没人点「继续安装」。
#
# 做法：install 在后台跑，同时轮询 uiautomator dump，按**文案**找到「继续安装」节点，
# 点它的几何中心。不盲点坐标：
#   · 这台机子的逻辑分辨率被改成 1080x2340（物理 720x1640），720 空间的旧坐标全部失效；
#   · 盲点容易点到右边的「拒绝」，反而把安装拒掉。
# 找不到按钮就不点，如实报告。倒计时只有 10 秒，轮询间隔要短。
#
# ⚠️ 不要为了省事把 `settings put secure adb_install_need_confirm 0`：HyperOS 上
#    0 的语义是自动**拒绝**，之后任何安装都秒失败，而且看不出原因。
#
# 用法：
#   scripts/hyperos-install.sh <apk> [<apk> ...]
#   ANDROID_SERIAL=<serial> scripts/hyperos-install.sh <apk>     （接了多台设备时必须指定）
set -u

if [[ $# -lt 1 ]]; then
  echo "用法: $0 <apk> [<apk> ...]" >&2
  exit 2
fi
command -v adb >/dev/null || { echo "需要 adb" >&2; exit 2; }
command -v python3 >/dev/null || { echo "需要 python3" >&2; exit 2; }

SERIAL="${ANDROID_SERIAL:-}"
if [[ -z "$SERIAL" ]]; then
  SERIAL="$(adb devices | awk '$2 == "device" { print $1 }')"
  if [[ "$(printf '%s\n' "$SERIAL" | grep -c .)" != 1 ]]; then
    echo "检测到 0 台或多台设备，请用 ANDROID_SERIAL 指定：$(printf '%s ' $SERIAL)" >&2
    exit 2
  fi
fi
echo "设备: $SERIAL"

# 在 uiautomator dump 里找「继续安装」（text 或 content-desc），输出中心坐标。
FIND_BTN='
import re, sys
xml = sys.stdin.buffer.read().decode("utf-8", "replace")
for node in re.findall(r"<node[^>]*>", xml):
    if any("%s=\"%s\"" % (attr, text) in node
           for attr in ("text", "content-desc") for text in ("继续安装", "Continue to install", "Install anyway")):
        b = re.search(r"bounds=\"\[(\d+),(\d+)\]\[(\d+),(\d+)\]\"", node)
        if b:
            x1, y1, x2, y2 = map(int, b.groups())
            print((x1 + x2) // 2, (y1 + y2) // 2)
            break
'

adb -s "$SERIAL" shell input keyevent KEYCODE_WAKEUP >/dev/null 2>&1
adb -s "$SERIAL" shell wm dismiss-keyguard >/dev/null 2>&1

rc_all=0
for apk in "$@"; do
  if [[ ! -f "$apk" ]]; then echo "❌ 找不到文件: $apk" >&2; rc_all=1; continue; fi
  echo "── 安装 $(basename "$apk")（$(du -h "$apk" | cut -f1)）"
  out="$(mktemp "${TMPDIR:-/tmp}/hyperos-install.XXXXXX")"
  adb -s "$SERIAL" install -r "$apk" > "$out" 2>&1 &
  inst=$!
  tapped=0
  # 倒计时 10 秒；uiautomator dump 自身要 1~2 秒，所以最多探 12 轮。
  for _ in $(seq 1 12); do
    sleep 0.6
    kill -0 "$inst" 2>/dev/null || break
    adb -s "$SERIAL" shell uiautomator dump /sdcard/hyperos-install-ui.xml >/dev/null 2>&1
    xy="$(adb -s "$SERIAL" exec-out cat /sdcard/hyperos-install-ui.xml 2>/dev/null | python3 -c "$FIND_BTN" | tail -1)"
    if [[ -n "$xy" ]]; then
      echo "   确认框已出现，点「继续安装」($xy)"
      adb -s "$SERIAL" shell input tap $xy >/dev/null 2>&1
      tapped=1
      break
    fi
  done
  wait "$inst"; rc=$?
  [[ "$tapped" == 0 ]] && echo "   （未出现安装确认框）"
  tail -1 "$out" | sed 's/^/   /'
  rm -f "$out"
  adb -s "$SERIAL" shell rm -f /sdcard/hyperos-install-ui.xml >/dev/null 2>&1
  [[ $rc -eq 0 ]] && echo "   ✅ 成功" || { echo "   ❌ 失败 (exit=$rc)"; rc_all=1; }
done
exit $rc_all
