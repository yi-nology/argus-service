#!/usr/bin/env bash
# check-openapi-drift.sh —— OpenAPI 产物漂移门禁（D7，CI 挂载点）。
# 重新生成 docs/api/openapi.yaml 后 git diff --exit-code：生成物与 IDL/手挂
# 路由不同步（IDL 改了没重生成、或手改生成物）即红。
# 用法：scripts/check-openapi-drift.sh（退出码 0=同步，非 0=漂移）。
set -euo pipefail

cd "$(dirname "$0")/.."

go run ./scripts/openapi-gen -idl idl -out docs/api/openapi.yaml

if ! git diff --exit-code -- docs/api/openapi.yaml; then
  echo "openapi 漂移：docs/api/openapi.yaml 与 idl/*.thrift / 手挂路由不同步。" >&2
  echo "修复：make openapi-gen 后提交生成物。" >&2
  exit 1
fi
echo "openapi 同步 OK"
