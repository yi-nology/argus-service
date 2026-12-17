# Argus 镜像（design §6：学习期本机/内网；集群部署推 Harbor 走 buildkit+ArgoCD）
# 依赖处理（v3.1 起 go mod 模式，不再 vendor）：
#   ekit（git.example.com 私有）走 BuildKit SSH 挂载直拉（insteadOf 重写为 git@），
#   其余公共依赖走 GOPROXY。构建机器需：DOCKER_BUILDKIT=1 且 ssh-agent 装有 forgejo key
#   （make docker 已带 --ssh default）。glebarez/sqlite 为纯 Go 驱动，CGO_ENABLED=0 静态编译；
#   运行层需要 git（>= 2.41，workcopy 浅克隆 + OCR review）与 ca-certificates（平台/LLM HTTPS）。
#   默认内置最新 alibaba/open-code-review（/opt/argus/bin/ocr），按 TARGETARCH 双架构 sha256 校验。
#   默认内置 Archify CLI（/opt/archify/bin/archify.mjs + Node 运行时），供
#   ARGUS_ARCHIFY_BIN 启用的 R4 code-analysis 静态架构诊断（#229）。
# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS builder
WORKDIR /src
RUN apk add --no-cache git openssh
COPY go.mod go.sum ./
COPY . .
RUN git config --global url."git@git.example.com:".insteadOf "https://git.example.com/" && \
    git config --global --add safe.directory /src
# TARGETARCH 由 buildx 按 --platform 自动注入（#77）：不设默认值——注入失效时
# go build 直接报错（unknown target architecture），绝不静默产出错架构镜像
# （历史形态 ARG TARGETARCH=amd64：多平台构建注入失效会兜到 amd64，产出
# 标 arm64 实为 amd64 的不可部署镜像，v7.0.0 起全部中招）。
ARG TARGETARCH
# 版本元数据（v3.147.0）：--build-arg VERSION=v3.x.y GIT_COMMIT=abc123 注入 main.version 与
# oekit core/version（/version 端点）；不传保持 dev/unknown。
ARG VERSION=dev
ARG GIT_COMMIT=unknown
RUN --mount=type=ssh \
    GOPRIVATE=git.example.com/* GOINSECURE=git.example.com/* GOPROXY=https://goproxy.cn,direct \
    CGO_ENABLED=0 GOARCH=${TARGETARCH} \
    go build -mod=mod -trimpath -ldflags "-s -w -X main.version=${VERSION} -X github.com/oekit/core/version.Version=${VERSION} -X github.com/oekit/core/version.BuildCommit=${GIT_COMMIT}" -o /out/argus .

# OCR（alibaba/open-code-review）默认内置阶段：在宿主架构零 QEMU 下载目标架构静态二进制，
# 按版本 + 双架构 sha256 双钉死（§8 供应链信任），独立层缓存不随 Go 源码变更失效。
FROM --platform=$BUILDPLATFORM alpine:3.20 AS ocr-fetch
ARG TARGETARCH
ARG OCR_VERSION=v1.14.8
ARG OCR_SHA256_AMD64=fd82b5ddc1599fbad0680231a74e5292d4d7158522642e06c9229ed6ef32365f
ARG OCR_SHA256_ARM64=09b9eef03fc433742ba224dfdc9036603ca4d4e5c9b58cb8716009332bded040
RUN apk add --no-cache ca-certificates curl && \
    case "${TARGETARCH}" in \
      amd64) WANT="${OCR_SHA256_AMD64}" ;; \
      arm64) WANT="${OCR_SHA256_ARM64}" ;; \
      *) echo "unsupported TARGETARCH=${TARGETARCH}" >&2; exit 1 ;; \
    esac && \
    curl -fsSL --retry 4 --retry-delay 2 \
      -o /tmp/ocr \
      "https://github.com/alibaba/open-code-review/releases/download/${OCR_VERSION}/opencodereview-linux-${TARGETARCH}" && \
    echo "${WANT}  /tmp/ocr" | sha256sum -c - && \
    chmod 0755 /tmp/ocr

# Archify CLI 阶段（#229）：与 deploy/archify 渲染容器同源（node:22-alpine +
# archify 仓库），把 Node 运行时与 /opt/archify 拷入运行层；运行层补齐
# libstdc++/libgcc 共享库（alpine 运行镜像默认不带）。
FROM node:22-alpine AS archify-fetch
ARG ARCHIFY_REPO=https://github.com/tt-a1i/archify.git
ARG ARCHIFY_REF=main
RUN apk add --no-cache git && \
    git clone --depth 1 --branch "${ARCHIFY_REF}" "${ARCHIFY_REPO}" /tmp/archify-src && \
    mkdir -p /out && cp -a /tmp/archify-src/archify /out/archify

FROM alpine:3.20
RUN apk add --no-cache git ca-certificates tzdata && \
    addgroup -S argus -g 1000 && adduser -S argus -G argus -u 1000
WORKDIR /app
COPY --from=builder /out/argus /app/argus
# 旧 sidecar 清单以 /app/ocrshim 启动；单二进制 + argv0 路由保持兼容。
RUN ln -s /app/argus /app/ocrshim
# 默认内置最新 open-code-review CLI（§8 白名单路径 /opt/argus/bin/ocr）
COPY --from=ocr-fetch /tmp/ocr /opt/argus/bin/ocr
# 内置 Archify CLI + Node 运行时（ARGUS_ARCHIFY_BIN=/opt/archify/bin/archify.mjs）
COPY --from=archify-fetch /usr/local/bin/node /usr/local/bin/node
COPY --from=archify-fetch /usr/lib/libstdc++.so.6* /usr/lib/
COPY --from=archify-fetch /usr/lib/libgcc_s.so.1 /usr/lib/
COPY --from=archify-fetch /out/archify /opt/archify
COPY plugins.example.yaml /app/plugins.yaml
COPY skills /app/skills
# 工作副本沙箱、SQLite 库与 OCR 配置/会话目录归属非 root 用户
RUN mkdir -p /data /home/argus/.opencodereview && \
    chown -R argus:argus /app /data /home/argus /opt/archify
USER 1000:1000

LABEL org.opencontainers.image.title="argus" \
      org.opencontainers.image.description="可插拔多 Agent 审查平台（PR Bot / TaskAPI）" \
      org.opencontainers.image.source="https://github.com/yi-nology/argus-service" \
      org.opencontainers.image.vendor="enjoydream"

ENV ARGUS_ADDR=:8899 \
    ARGUS_DB_DSN=/data/argus.db \
    ARGUS_WORK_ROOT=/data/work \
    ARGUS_PLUGINS=/app/plugins.yaml \
    ARGUS_SKILLS_DIR=/app/skills \
    ARCHIFY_UPDATE_CHECK_DISABLED=1 \
    ARCHIFY_UPDATE_NOTICE_DISABLED=1
EXPOSE 8899
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=3s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8899/readyz || exit 1

ENTRYPOINT ["/app/argus"]
