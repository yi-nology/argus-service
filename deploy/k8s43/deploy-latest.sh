#!/usr/bin/env bash
# deploy-latest.sh —— k3s43 一键部署最新 main 镜像。
# 流程：镜像存在性检查 → helm lint → 升级前 PG 备份 → helm upgrade（同时切
# argus 与 argus-archify 镜像 tag）→ rollout → /readyz + /version + archify 冒烟。
#
# 用法：
#   ./deploy/k8s43/deploy-latest.sh [TAG] [--dry-run] [--skip-backup] [--no-image-check]
#   TAG 缺省为当前 HEAD 的 sha-<7位>；也可用环境变量 TAG=sha-xxxxxxx。
# 前置：main CI 已构建 ghcr.io/yi-nology/{argus,argus-archify}:TAG（多架构）。
set -euo pipefail

usage() {
  cat <<'EOF'
用法: deploy-latest.sh [TAG] [选项]
  TAG                镜像 tag（默认 sha-<当前 HEAD 短 SHA>；也支持环境变量 TAG）
  --dry-run          只打印命令，不执行
  --skip-backup      跳过升级前 PostgreSQL 备份 Job
  --no-image-check   跳过 GHCR 镜像存在性检查（离线/无 docker 环境）
  -h, --help         显示本帮助
EOF
}

DRY_RUN=0
SKIP_BACKUP=0
NO_IMAGE_CHECK=0
TAG_ARG=""
while [ $# -gt 0 ]; do
  case "$1" in
    --dry-run) DRY_RUN=1 ;;
    --skip-backup) SKIP_BACKUP=1 ;;
    --no-image-check) NO_IMAGE_CHECK=1 ;;
    -h|--help) usage; exit 0 ;;
    -*) echo "未知选项: $1" >&2; usage >&2; exit 2 ;;
    *)
      if [ -n "$TAG_ARG" ]; then
        echo "多余参数: $1" >&2; usage >&2; exit 2
      fi
      TAG_ARG="$1"
      ;;
  esac
  shift
done

cd "$(dirname "$0")/../.."

TAG="${TAG:-${TAG_ARG:-sha-$(git rev-parse --short=7 HEAD)}}"
NS="${NS:-argus}"
RELEASE="${RELEASE:-argus}"
CHART="${CHART:-deploy/helm/argus}"
VALUES="${VALUES:-deploy/helm/argus/values-k3s43.yaml}"

say() { printf '[%s] %s\n' "$(date '+%F %T')" "$*"; }
run() {
  if [ "$DRY_RUN" -eq 1 ]; then
    printf '[dry-run]'
    printf ' %q' "$@"
    printf '\n'
    return 0
  fi
  "$@"
}

say "目标版本: ${TAG}（release=${RELEASE}, namespace=${NS}）"
if [ "$DRY_RUN" -eq 0 ]; then
  command -v kubectl >/dev/null 2>&1 || { echo "缺 kubectl" >&2; exit 1; }
  command -v helm >/dev/null 2>&1 || { echo "缺 helm" >&2; exit 1; }
fi

if [ "$DRY_RUN" -eq 0 ] && [ "$NO_IMAGE_CHECK" -eq 0 ] && command -v docker >/dev/null 2>&1; then
  for repo in argus argus-archify; do
    say "检查镜像 ghcr.io/yi-nology/${repo}:${TAG}"
    if ! docker manifest inspect "ghcr.io/yi-nology/${repo}:${TAG}" >/dev/null 2>&1; then
      echo "镜像不存在或不可访问: ghcr.io/yi-nology/${repo}:${TAG}" >&2
      echo "等待 main CI image job 完成，或显式传已构建的 TAG；镜像不可查时可加 --no-image-check" >&2
      exit 1
    fi
  done
fi

run helm lint "$CHART" -f "$VALUES" --set "image.tag=${TAG}" --set "archify.image.tag=${TAG}"

if [ "$SKIP_BACKUP" -eq 0 ]; then
  BACKUP_JOB="pre-upgrade-$(date +%s)"
  say "触发升级前备份 Job: ${BACKUP_JOB}"
  run kubectl -n "$NS" create job --from=cronjob/argus-pg-backup "$BACKUP_JOB"
  run kubectl -n "$NS" wait --for=condition=complete "job/${BACKUP_JOB}" --timeout=180s
  if [ "$DRY_RUN" -eq 0 ]; then
    kubectl -n "$NS" logs "job/${BACKUP_JOB}" --tail=3 || true
  fi
fi

say "Helm 升级（同时切换 argus 与 argus-archify 镜像 tag）"
run helm upgrade "$RELEASE" "$CHART" -n "$NS" -f "$VALUES" \
  --set "image.tag=${TAG}" --set "archify.image.tag=${TAG}" \
  --force-conflicts --timeout 5m

say "等待滚动收敛"
run kubectl -n "$NS" rollout status deploy/argus --timeout=300s
run kubectl -n "$NS" rollout status deploy/argus-archify --timeout=180s

if [ "$DRY_RUN" -eq 0 ]; then
  READY="$(kubectl -n "$NS" exec deploy/argus -- sh -c 'wget -qO- http://127.0.0.1:8899/readyz')"
  case "$READY" in
    *'"status":"ok"'*) say "readyz OK" ;;
    *) echo "readyz 冒烟失败: ${READY}" >&2; exit 1 ;;
  esac
  VER="$(kubectl -n "$NS" exec deploy/argus -- sh -c 'wget -qO- http://127.0.0.1:8899/version')"
  if printf '%s' "$VER" | grep -qF "\"version\":\"${TAG}\""; then
    say "version OK: ${TAG}"
  else
    echo "version 冒烟失败（期望 ${TAG}）: ${VER}" >&2
    exit 1
  fi
  AH="$(kubectl -n "$NS" exec deploy/argus-archify -- sh -c 'wget -qO- http://127.0.0.1:3100/healthz')"
  case "$AH" in
    *'"ok":true'*) say "archify healthz OK" ;;
    *) echo "archify 冒烟失败: ${AH}" >&2; exit 1 ;;
  esac
  helm history "$RELEASE" -n "$NS" | tail -3
fi

say "部署完成: ${TAG}"
