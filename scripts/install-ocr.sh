#!/usr/bin/env bash
# 安装最新 OCR（alibaba/open-code-review）到 /opt/argus/bin/ocr —— design §8 供应链信任：
# 优先下载官方 GitHub Release 预编译静态二进制并核对官方 sha256sum.txt（可再叠加 OCR_CHECKSUM
# 双重校验）；离线场景支持 OCR_BIN，源码场景支持 OCR_BUILD_FROM_SOURCE=1。
#
# 用法：
#   ./scripts/install-ocr.sh                             # 默认安装最新已验证版 v1.14.8
#   OCR_VERSION=latest ./scripts/install-ocr.sh          # 动态拉取 GitHub 最新正式版
#   OCR_VERSION=v1.14.8 OCR_CHECKSUM=<sha256> ./scripts/install-ocr.sh
#   OCR_BIN=/path/to/ocr ./scripts/install-ocr.sh        # 离线二进制安装
set -euo pipefail

DEST="${OCR_DEST:-/opt/argus/bin/ocr}"
REPO_SLUG="${OCR_REPO_SLUG:-alibaba/open-code-review}"
REPO="${OCR_REPO:-https://github.com/${REPO_SLUG}}"
VERSION="${OCR_VERSION:-v1.14.8}"
CHECKSUM="${OCR_CHECKSUM:-}"
BUILD_FROM_SOURCE="${OCR_BUILD_FROM_SOURCE:-0}"

detect_platform() {
  local os arch
  os="$(uname -s | tr '[:upper:]' '[:lower:]')"
  case "$os" in
    linux|darwin) ;;
    *) echo "不支持的操作系统: $os" >&2; exit 1 ;;
  esac
  arch="$(uname -m)"
  case "$arch" in
    x86_64|amd64) arch="amd64" ;;
    aarch64|arm64) arch="arm64" ;;
    *) echo "不支持的架构: $arch" >&2; exit 1 ;;
  esac
  echo "${os}-${arch}"
}

resolve_latest_version() {
  local tag
  tag="$(curl -fsSL "https://api.github.com/repos/${REPO_SLUG}/releases/latest" \
    | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
  [[ -n "$tag" ]] || { echo "无法解析 ${REPO_SLUG} 最新版本号" >&2; exit 1; }
  echo "$tag"
}

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

install_from_local_bin() {
  local src="$1"
  mkdir -p "$(dirname "$DEST")"
  install -m 0755 "$src" "$DEST"
  echo "已安装（本地二进制）: $DEST"
}

install_from_release() {
  local ver="$VERSION"
  if [[ "$ver" == "latest" ]]; then
    ver="$(resolve_latest_version)"
    echo "解析到最新版本: $ver"
  fi
  local plat asset base_url tmp want got
  plat="$(detect_platform)"
  asset="opencodereview-${plat}"
  base_url="https://github.com/${REPO_SLUG}/releases/download/${ver}"
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' RETURN

  echo "下载 ${asset} (${ver}) ..."
  curl -fsSL --retry 3 --retry-delay 2 -o "$tmp/$asset" "${base_url}/${asset}"
  curl -fsSL --retry 3 --retry-delay 2 -o "$tmp/sha256sum.txt" "${base_url}/sha256sum.txt"

  want="$(awk -v a="$asset" '$2 == a {print $1}' "$tmp/sha256sum.txt" | head -n 1)"
  [[ -n "$want" ]] || { echo "sha256sum.txt 未找到 ${asset} 校验项" >&2; exit 1; }
  got="$(sha256_file "$tmp/$asset")"
  if [[ "$got" != "$want" ]]; then
    echo "官方 sha256 校验失败: want=${want} got=${got}" >&2
    exit 1
  fi
  echo "官方 sha256 校验通过: $got"

  mkdir -p "$(dirname "$DEST")"
  install -m 0755 "$tmp/$asset" "$DEST"
  echo "已安装（官方 Release ${ver} / ${plat}）: $DEST"
}

install_from_source() {
  local commit="${VERSION:-main}"
  local tmp
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' RETURN
  echo "克隆 $REPO @ $commit ..."
  git clone --depth 1 --branch "$commit" "$REPO" "$tmp/src" 2>/dev/null \
    || git clone "$REPO" "$tmp/src"
  git -C "$tmp/src" checkout --force "$commit"
  echo "构建中（CGO_ENABLED=0）..."
  (cd "$tmp/src" && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$tmp/ocr" ./cmd/opencodereview)
  mkdir -p "$(dirname "$DEST")"
  install -m 0755 "$tmp/ocr" "$DEST"
  echo "已安装（源码构建 @ ${commit}）: $DEST"
}

verify_checksum() {
  local got
  got="$(sha256_file "$DEST")"
  if [[ -n "$CHECKSUM" ]]; then
    if [[ "$got" != "$CHECKSUM" ]]; then
      echo "OCR_CHECKSUM 校验失败: want=${CHECKSUM} got=${got}" >&2
      exit 1
    fi
    echo "OCR_CHECKSUM 校验通过: $CHECKSUM"
  else
    echo "产物 sha256: $got"
  fi
}

main() {
  if [[ -n "${OCR_BIN:-}" ]]; then
    [[ -x "$OCR_BIN" ]] || { echo "OCR_BIN 不可执行: $OCR_BIN" >&2; exit 1; }
    install_from_local_bin "$OCR_BIN"
  elif [[ "$BUILD_FROM_SOURCE" == "1" ]]; then
    install_from_source
  else
    install_from_release
  fi
  verify_checksum
  echo "验证: $DEST --version"
  "$DEST" --version || "$DEST" --help >/dev/null
  echo "OCR 安装完成。"
  echo "  cli 直连通道（推荐，镜像默认启用）: plugins.yaml cmd=[\"$DEST\", \"review\", \"--format\", \"json\", \"--audience\", \"agent\"]"
  echo "  delegate 委托前置（零额外 LLM）: ARGUS_OCR_BIN=${DEST}"
  echo "  MCP sidecar 通道（可选）: argus ocrshim -ocr-bin ${DEST}"
}

main "$@"
