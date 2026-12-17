# argus-archify —— 独立无状态 Archify 渲染与静态结构诊断容器（#226 / #229 / #230）
# 仅内网暴露 3100 端口，由 argus 后端按 ARGUS_ARCHIFY_URL 代理调用。

FROM node:22-alpine

ARG ARCHIFY_REPO=https://github.com/tt-a1i/archify.git
ARG ARCHIFY_REF=main

RUN apk add --no-cache git python3 ca-certificates && \
    addgroup -S archify -g 1000 && adduser -S archify -G archify -u 1000

WORKDIR /opt/archify
RUN git clone --depth 1 --branch "${ARCHIFY_REF}" "${ARCHIFY_REPO}" /tmp/archify-src && \
    cp -a /tmp/archify-src/archify/. /opt/archify/ && \
    rm -rf /tmp/archify-src && \
    chown -R 1000:1000 /opt/archify

COPY deploy/archify/server.mjs /app/server.mjs

USER 1000:1000
ENV ARCHIFY_HOST=0.0.0.0 \
    ARCHIFY_PORT=3100 \
    ARCHIFY_BIN=/opt/archify/bin/archify.mjs \
    ARCHIFY_UPDATE_CHECK_DISABLED=1 \
    ARCHIFY_UPDATE_NOTICE_DISABLED=1

EXPOSE 3100

HEALTHCHECK --interval=15s --timeout=3s --retries=3 \
    CMD wget -qO- http://127.0.0.1:3100/healthz || exit 1

ENTRYPOINT ["node", "/app/server.mjs"]
