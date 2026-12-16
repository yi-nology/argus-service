#!/usr/bin/env bash
# archify-check.sh —— 可选的 Archify 架构 IR 校验 + Go code-analysis 诊断（#228 / #226 Layer 1）。
# 不接入纯 Go make 门禁：工具缺失时明确提示并退出 0，不阻断 Go 构建。
# 解析顺序：ARGUS_ARCHIFY_BIN > PATH 中的 archify > ARGUS_ARCHIFY_HOME/archify/bin/archify.mjs
# 用法：
#   scripts/archify-check.sh                 # validate IR + code-analysis check (go)
#   scripts/archify-check.sh --validate-only # 只校验 IR
# 报告默认写 .archify-report/（已 gitignore），可用 ARCHIFY_REPORT_DIR 覆盖。
set -euo pipefail
cd "$(dirname "$0")/.."

IR="docs/architecture/argus-service.architecture.json"
if [[ ! -f "$IR" ]]; then
  echo "✗ 缺少 Architecture IR: $IR" >&2
  exit 1
fi

bin=""
if [[ -n "${ARGUS_ARCHIFY_BIN:-}" ]]; then
  bin="$ARGUS_ARCHIFY_BIN"
elif command -v archify >/dev/null 2>&1; then
  bin="$(command -v archify)"
elif [[ -n "${ARGUS_ARCHIFY_HOME:-}" && -f "$ARGUS_ARCHIFY_HOME/archify/bin/archify.mjs" ]]; then
  bin="$ARGUS_ARCHIFY_HOME/archify/bin/archify.mjs"
else
  echo "[archify-check] 未找到 archify（设置 ARGUS_ARCHIFY_BIN 或 ARGUS_ARCHIFY_HOME）；跳过可选架构诊断" >&2
  exit 0
fi

if [[ "$bin" == *.mjs ]]; then
  ARCHIFY=(node "$bin")
else
  ARCHIFY=("$bin")
fi

echo "[archify-check] validate $IR"
"${ARCHIFY[@]}" validate architecture "$IR" --quality standard --json >/dev/null
echo "[archify-check] ✓ Architecture IR 校验通过"

if [[ "${1:-}" == "--validate-only" ]]; then
  exit 0
fi

report_dir="${ARCHIFY_REPORT_DIR:-.archify-report}"
mkdir -p "$report_dir"
report="$report_dir/code-analysis.go.json"
fail_on="${ARCHIFY_FAIL_ON:-error}"
echo "[archify-check] code-analysis check --language go (fail-on=$fail_on)"
set +e
"${ARCHIFY[@]}" code-analysis check . --language go --ir "$IR" --json --out "$report_dir" --fail-on "$fail_on" > "$report"
rc=$?
set -e
if [[ -f "$report" ]]; then
  node -e '
    const fs = require("fs");
    const r = JSON.parse(fs.readFileSync(process.argv[1], "utf8"));
    const c = r.counts || {};
    console.log("[archify-check] findings=" + (c.findings ?? "?") + " error=" + (c.error ?? "?") + " warning=" + (c.warning ?? "?") + " info=" + (c.info ?? "?") + " verdict=" + (r.verdict ?? "?"));
  ' "$report" || true
  echo "[archify-check] 报告: $report"
fi
if [[ $rc -ne 0 ]]; then
  echo "✗ code-analysis check 未通过（rc=$rc, fail-on=${fail_on}）" >&2
  exit $rc
fi
echo "[archify-check] ✓ code-analysis check 通过"
