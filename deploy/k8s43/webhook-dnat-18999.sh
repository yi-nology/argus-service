#!/usr/bin/env bash
# webhook-dnat-18999.sh —— 43 主机「om-gitlab → argus 直连 18999」端口转发安装器。
#
# 背景（2026-12-04 实测定论）：
#   om-gitlab 网段到 10.60.226.43 的访问按端口放行——30899 拒、18999 通
#   （test-webhook 实弹：30899 全失败 "Failed to open TCP connection"，
#    18999 返回 argus JSON 往返实证）。因此 45 仓 webhook 全量从
#   215 前门（http://10.44.129.215:8899）切到直连 http://10.60.226.43:18999。
#
# 18999 不在 k3s 默认 NodePort 范围（30000-32767）内，采用宿主机 iptables
# 直接跳进 kube-proxy 的 KUBE-EXT 服务链（= 完全复刻外部 NodePort 路径，
# Pod 换 IP 自动跟随，无需关心 endpoint 变化）。
#
# 用法（在 43 主机 root 执行）：
#   bash webhook-dnat-18999.sh install   # 幂等安装规则 + systemd 持久化
#   bash webhook-dnat-18999.sh remove    # 拆除规则与持久化（回滚到 215 前门）
#
# 回滚：remove 后把 GitLab 各仓钩子 URL 改回
#   http://10.44.129.215:8899/webhook/gitlab （215 前门，保留为回滚锚），
#   并把 argus-env 的 ARGUS_PUBLIC_URL 同步改回。
#
# ⚠️ 依赖：kube-proxy iptables 模式；Service argus 删除重建会使链名 hash 变化
#   ——本脚本每次安装时动态解析链名，systemd unit 亦在每次开机时动态重解析。

set -euo pipefail

NODE_IP="${NODE_IP:-10.60.226.43}"
WEB_PORT="${WEB_PORT:-18999}"
SVC_NODEPORT="${SVC_NODEPORT:-30899}"

resolve_chain() {
  iptables -t nat -S KUBE-NODEPORTS |
    grep -- "--dport ${SVC_NODEPORT}" |
    grep -o 'KUBE-EXT-[A-Za-z0-9]*' |
    head -1
}

add_rules() {
  local chain=$1
  iptables -t nat -C PREROUTING -p tcp -d "${NODE_IP}" --dport "${WEB_PORT}" -j "$chain" 2>/dev/null ||
    iptables -t nat -A PREROUTING -p tcp -d "${NODE_IP}" --dport "${WEB_PORT}" -j "$chain"
  iptables -t nat -C OUTPUT -p tcp -d "${NODE_IP}" --dport "${WEB_PORT}" -j "$chain" 2>/dev/null ||
    iptables -t nat -A OUTPUT -p tcp -d "${NODE_IP}" --dport "${WEB_PORT}" -j "$chain"
}

remove_rules() {
  while iptables -t nat -D PREROUTING -p tcp -d "${NODE_IP}" --dport "${WEB_PORT}" -j "${1}" 2>/dev/null; do :; done
  while iptables -t nat -D OUTPUT -p tcp -d "${NODE_IP}" --dport "${WEB_PORT}" -j "${1}" 2>/dev/null; do :; done
  # 兼容清理历史实验形态（DNAT 指向 NodePort / Pod IP 的残留规则）
  while iptables -t nat -D PREROUTING -p tcp -d "${NODE_IP}" --dport "${WEB_PORT}" -j DNAT 2>/dev/null; do :; done
  while iptables -t nat -D OUTPUT -p tcp -d "${NODE_IP}" --dport "${WEB_PORT}" -j DNAT 2>/dev/null; do :; done
}

write_unit() {
  local chain=$1
  cat > /etc/systemd/system/argus-webhook-dnat.service <<UNIT
[Unit]
Description=Argus webhook port forward ${WEB_PORT} -> kube-proxy argus:8899 (dynamic KUBE-EXT chain)
After=network-online.target k3s.service
Wants=network-online.target

[Service]
Type=oneshot
ExecStart=/bin/sh -c 'CHAIN=\$(iptables -t nat -S KUBE-NODEPORTS | grep -- "--dport ${SVC_NODEPORT}" | grep -o "KUBE-EXT-[A-Za-z0-9]*" | head -1); [ -n "\$CHAIN" ] || { echo "argus KUBE-EXT chain not found"; exit 1; }; iptables -t nat -C PREROUTING -p tcp -d ${NODE_IP} --dport ${WEB_PORT} -j \$CHAIN 2>/dev/null || iptables -t nat -A PREROUTING -p tcp -d ${NODE_IP} --dport ${WEB_PORT} -j \$CHAIN; iptables -t nat -C OUTPUT -p tcp -d ${NODE_IP} --dport ${WEB_PORT} -j \$CHAIN 2>/dev/null || iptables -t nat -A OUTPUT -p tcp -d ${NODE_IP} --dport ${WEB_PORT} -j \$CHAIN'
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  systemctl enable argus-webhook-dnat.service >/dev/null
}

case "${1:-}" in
  install)
    CHAIN=$(resolve_chain)
    [ -n "$CHAIN" ] || { echo "ERROR: argus KUBE-EXT chain not found (kube-proxy iptables mode?)"; exit 1; }
    echo "resolved chain: $CHAIN"
    add_rules "$CHAIN"
    write_unit "$CHAIN"
    systemctl restart argus-webhook-dnat.service
    systemctl is-active argus-webhook-dnat.service
    echo "OK: ${NODE_IP}:${WEB_PORT} -> kube-proxy (${CHAIN}); test: curl http://${NODE_IP}:${WEB_PORT}/version"
    ;;
  remove)
    CHAIN=$(resolve_chain)
    if [ -n "$CHAIN" ]; then remove_rules "$CHAIN"; fi
    remove_rules "KUBE-EXT-DFGEDSSZEY2S5FBD" # 旧硬编码链名兼容清理
    systemctl disable --now argus-webhook-dnat.service 2>/dev/null || true
    rm -f /etc/systemd/system/argus-webhook-dnat.service
    systemctl daemon-reload
    echo "OK: 18999 转发已拆除；请同步把 GitLab 钩子与 ARGUS_PUBLIC_URL 改回 215 前门"
    ;;
  *)
    echo "usage: $0 install|remove" >&2
    exit 2
    ;;
esac
