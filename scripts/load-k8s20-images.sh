#!/bin/bash
# 把本地 docker 镜像加载进 20 环境 k3s（imgloader 节点 /var/tmp/vrms-images + k3s ctr import）。
# 用法：bash scripts/load-k8s20-images.sh [image...]
# 缺省加载 argus:v9.11.0 与 argus-frontend:v9.11.0；只打 rpi5-021（argus 工作负载 pin 节点）。
set -u
export KUBECONFIG=${KUBECONFIG:-$HOME/.kube/rpi-k3s.yaml}
NS=${NS:-vrms}
NODE=${NODE:-rpi5-021}
LOG=${LOG:-/tmp/argus-k8s20-load.log}
IMAGES=("$@")
if [ ${#IMAGES[@]} -eq 0 ]; then
  IMAGES=(argus:v9.11.0 argus-frontend:v9.11.0)
fi

DIST=$(mktemp -d /tmp/argus-imgs.XXXXXX)
: > "$LOG"
POD=$(kubectl -n "$NS" get pods -l app=imgloader --field-selector spec.nodeName=$NODE -o jsonpath='{.items[0].metadata.name}')
if [ -z "$POD" ]; then
  echo "找不到 $NODE 上的 imgloader pod" >&2
  exit 1
fi
echo "imgloader pod=$POD node=$NODE" | tee -a "$LOG"

for img in "${IMAGES[@]}"; do
  safe=$(echo "$img" | tr '/:' '__')
  tar="$DIST/$safe.tar"
  echo ">> save $img" | tee -a "$LOG"
  docker save "$img" -o "$tar"
  gzip -9 -f "$tar"
  tgz="$tar.gz"
  echo ">> cp $tgz -> $POD" | tee -a "$LOG"
  if ! kubectl -n "$NS" cp "$tgz" "$POD:/imgs/$safe.tar.gz" >>"$LOG" 2>&1; then
    kubectl -n "$NS" exec "$POD" -- rm -f "/imgs/$safe.tar.gz" >>"$LOG" 2>&1
    kubectl -n "$NS" cp "$tgz" "$POD:/imgs/$safe.tar.gz" >>"$LOG" 2>&1 || { echo "!! cp failed $img" | tee -a "$LOG"; exit 1; }
  fi
  remote_size=$(kubectl -n "$NS" exec "$POD" -- stat -c %s "/imgs/$safe.tar.gz" 2>/dev/null || echo 0)
  local_size=$(stat -f %z "$tgz" 2>/dev/null || stat -c %s "$tgz")
  if [ "$remote_size" != "$local_size" ]; then
    echo "!! size mismatch $img local=$local_size remote=$remote_size" | tee -a "$LOG"
    exit 1
  fi
  echo ">> import $img" | tee -a "$LOG"
  kubectl -n "$NS" exec "$POD" -- sh -c \
    "gzip -df /imgs/$safe.tar.gz && nsenter -t 1 -m -u -i -n -p -- k3s ctr -n k8s.io images import /var/tmp/vrms-images/$safe.tar" \
    >>"$LOG" 2>&1 || { echo "!! import failed $img" | tee -a "$LOG"; exit 1; }
  echo "OK $img" | tee -a "$LOG"
done
rm -rf "$DIST"
echo "LOAD-DONE $(date +%T)" | tee -a "$LOG"
