#!/usr/bin/env bash
# Deploy the canonical OpenPocket images to the 211 platform Compose stack.
#
#   build → 以 release 标签 load 到 211（不动 :amd64）→ 候选(绿)验收 → 切流
#
# 候选与切流的细节、边界见 deploy/bin/switch-211.sh（上传后在 211 上执行）。
# Production credentials and database settings remain operator-owned in
# /opt/kaixuan/stacks/platform/docker-compose.platform.yml on 211; this script
# never edits it.
#
# --backend-only：只换 pocketd。211 上 opencode_pocket_frontend 容器是 12-02 起
# 有意停着的（web 主站已迁到 k3s），不带这个参数会把它重建/拉起来。
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
HOST="${OPENPOCKET_SSH_HOST:-211}"
REMOTE_DIR="${OPENPOCKET_REMOTE_DIR:-/opt/kaixuan/stacks/platform}"
COMPOSE_FILE="${REMOTE_DIR}/docker-compose.platform.yml"
PROJECT="kaixuan-platform"
TAG="amd64"
BACKEND_ONLY=false
BUILD_ONLY=false
DRY_RUN=false
SKIP_CANDIDATE=false

while [[ $# -gt 0 ]]; do
  case "$1" in
    --dry-run) DRY_RUN=true; shift ;;
    --build-only) BUILD_ONLY=true; shift ;;
    --backend-only) BACKEND_ONLY=true; shift ;;
    --skip-candidate) SKIP_CANDIDATE=true; shift ;;
    --help)
      printf 'Usage: %s [--backend-only] [--build-only] [--skip-candidate] [--dry-run]\n' "$0"
      printf 'Build the linux/amd64 images, load them to 211 under a release tag, run the\n'
      printf 'candidate (green) smoke with the production env, then switch and verify health.\n'
      printf '  --backend-only    pocketd only (leaves the deliberately stopped frontend alone)\n'
      printf '  --skip-candidate  switch without the pre-switch verification (not recommended)\n'
      printf 'Env: OPENPOCKET_VERIFY_SKIP_CHAT=1 / OPENPOCKET_VERIFY_SKIP_AUTO=1 are passed to\n'
      printf '     scripts/verify-ecosystem-apis.sh during the candidate smoke.\n'
      exit 0 ;;
    *) printf 'Unknown argument: %s\n' "$1" >&2; exit 2 ;;
  esac
done

SERVICES='opencode_pocket_pocketd opencode_pocket_frontend'
if [[ "$BACKEND_ONLY" == true ]]; then SERVICES='opencode_pocket_pocketd'; fi

if [[ "$DRY_RUN" == true ]]; then
  printf 'Would build the linux/amd64 backend image%s, load it to %s as opencode-pocket:release-<RELEASE>,\n' \
    "$([[ "$BACKEND_ONLY" == true ]] && printf '' || printf ' + frontend image')" "$HOST"
  printf 'run the candidate smoke against the production env, then switch %s service(s): %s.\n' "$PROJECT" "$SERVICES"
  exit 0
fi

command -v docker >/dev/null
command -v ssh >/dev/null
command -v gzip >/dev/null

printf '== Build OpenPocket backend image for linux/amd64 ==\n'
# 宿主机交叉编译 + 纯 COPY 运行时层；OCI revision 标签取自当前 HEAD——请从已提交的树构建。
(cd "$ROOT_DIR" && OPP_IMAGE_TAG="$TAG" bash deploy/bin/build-images.sh --arch amd64 --backend-only)
EXPECTED_REV="$(docker image inspect "opencode-pocket:${TAG}" \
  --format '{{index .Config.Labels "org.opencontainers.image.revision"}}')"

if [[ "$BACKEND_ONLY" == false ]]; then
  printf '== Build OpenPocket same-origin frontend image ==\n'
  (cd "$ROOT_DIR" && MOBILE_ALLOW_EMPTY_API_BASE=1 docker buildx build \
    --builder amd64builder --platform linux/amd64 --load \
    -t "opencode-pocket-frontend:${TAG}" \
    -f Dockerfile.frontend .)
fi

if [[ "$BUILD_ONLY" == true ]]; then
  printf '== Build-only complete; images remain local. ==\n'
  exit 0
fi

# 生产现有镜像必须在（回滚锚点 + 服务契约）。
ssh "$HOST" "set -euo pipefail
  docker image inspect opencode-pocket:${TAG} >/dev/null
  docker compose -p '$PROJECT' -f '$COMPOSE_FILE' config --services | grep -qx opencode_pocket_pocketd"
if [[ "$BACKEND_ONLY" == false ]]; then
  ssh "$HOST" "set -euo pipefail
    docker image inspect opencode-pocket-frontend:${TAG} >/dev/null
    docker compose -p '$PROJECT' -f '$COMPOSE_FILE' config --services | grep -qx opencode_pocket_frontend"
fi

printf '== Load images to %s under release tags (production tags untouched) ==\n' "$HOST"
RELEASE="$(date -u +%Y%m%dT%H%M%SZ)"
docker tag "opencode-pocket:${TAG}" "opencode-pocket:release-${RELEASE}"
IMAGES=("opencode-pocket:release-${RELEASE}")
if [[ "$BACKEND_ONLY" == false ]]; then
  docker tag "opencode-pocket-frontend:${TAG}" "opencode-pocket-frontend:release-${RELEASE}"
  IMAGES+=("opencode-pocket-frontend:release-${RELEASE}")
fi
docker save "${IMAGES[@]}" | gzip | ssh "$HOST" 'gunzip | docker load'

printf '== Candidate smoke + switch on %s (release-%s, rev %s) ==\n' "$HOST" "$RELEASE" "$EXPECTED_REV"
REMOTE_SCRIPT="$(ssh "$HOST" 'mktemp "${TMPDIR:-/tmp}/openpocket-switch.XXXXXX.sh"')"
cleanup() { if [[ -n "${REMOTE_SCRIPT:-}" ]]; then ssh "$HOST" "rm -f '$REMOTE_SCRIPT'" || true; fi; }
trap cleanup EXIT
ssh "$HOST" "cat > '$REMOTE_SCRIPT' && chmod 700 '$REMOTE_SCRIPT'" < "$ROOT_DIR/deploy/bin/switch-211.sh"
VERIFY_B64="$(base64 < "$ROOT_DIR/scripts/verify-ecosystem-apis.sh" | tr -d '\n')"

ssh "$HOST" "PROJECT='$PROJECT' COMPOSE_FILE='$COMPOSE_FILE' RELEASE='$RELEASE' SERVICES='$SERVICES' \
  RUN_CANDIDATE='$([[ "$SKIP_CANDIDATE" == true ]] && echo false || echo true)' \
  VERIFY_B64='$VERIFY_B64' EXPECTED_REV='$EXPECTED_REV' \
  OPENPOCKET_VERIFY_SKIP_CHAT='${OPENPOCKET_VERIFY_SKIP_CHAT:-0}' \
  OPENPOCKET_VERIFY_SKIP_AUTO='${OPENPOCKET_VERIFY_SKIP_AUTO:-0}' \
  bash '$REMOTE_SCRIPT'"

printf '== OpenPocket deployment to %s verified; rollback anchors: rollback-%s ==\n' "$HOST" "$RELEASE"
printf 'Production acceptance (via nginx + Casdoor):\n'
printf "  POCKET_AUTH_MODE=sso-direct POCKET_API_BASE=https://openpocket.itestu.cn \\\n"
printf "    POCKET_AUTH_USER=<casdoor user> POCKET_AUTH_PASS=… scripts/verify-ecosystem-apis.sh\n"
