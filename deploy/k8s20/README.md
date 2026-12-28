# argus k8s 部署套件——10.10.10.20（rpi5-5-021）

10.10.10.20 与 .21 同机双 IP，主机名 rpi5-021，fuxi k3s 集群 control-plane 节点（taint CriticalAddonsOnly:NoExecute，本集群主从节点实际承载业务负载，无需 toleration）。argus systemd 裸机实例（v9.5.0，:13098）与 k8s 实例**并存**，k8s 为准。

## 拓扑

- 后端 `argus` Deployment **2 副本**（Recreate，pin rpi5-021）+ Service ClusterIP :8899
- 数据库 `argus-pg` Deployment ×1（postgres:16-alpine，PVC local-path 5Gi，pin rpi5-021）+ Service :5432
- 共享卷 `argus-data` PVC local-path 20Gi（workcopy/work/ocr-history/memory）
- 前端 `argus-frontend` ×1（镜像自带 nginx，ARGUS_UPSTREAM=argus:8899）+ NodePort **30897**
- 迁移 Job `argus-migrate`（ARGUS_MIGRATE_MODE=job 先行；业务 Pod verify 模式只校验）

## 应用顺序

1. secret/cm（argus-secret：LLM=阿里云团队版 Token Plan + PG DSN + 引导管理员；argus-config 25 键）
2. `kubectl apply -f 10-pvc.yaml 20-pg.yaml`
3. PG ready 后 `kubectl apply -f 50-migration-job.yaml` → wait complete
4. `kubectl apply -f 30-deployment.yaml 60-service.yaml`
5. `kubectl apply -f 40-frontend.yaml`

## 滚动升级

业务 Pod 以 `ARGUS_MIGRATE_MODE=verify` 只校验不迁移，schema 变更一律由迁移 Job 先行：

1. 确认无在途任务（`tasks` 表无非终态行），`pg_dump` 留一份回滚锚；
2. 改 `50-migration-job.yaml` 的镜像为新 tag → `kubectl -n argus-rpi5 delete job argus-migrate --ignore-not-found`
   → `kubectl -n argus-rpi5 apply -f 50-migration-job.yaml`
   → `kubectl -n argus-rpi5 wait --for=condition=complete job/argus-migrate --timeout=7m`
   （Job 对象不可变，旧 Job 需先删；迁移幂等，重复执行零副作用）；
3. `kubectl -n argus-rpi5 set image deploy/argus argus=<新镜像>`
   → `kubectl -n argus-rpi5 rollout status deploy/argus --timeout=8m`（Recreate 策略，秒级全停）；
4. 前端同法：`kubectl -n argus-rpi5 set image deploy/argus-frontend frontend=<新镜像>`；
5. 验收：节点上 `curl http://127.0.0.1:30897/api/version` 回报新 tag、`/api/readyz` 200、
   `kubectl -n argus-rpi5 logs deploy/argus --tail=200 | grep '"level":"ERROR"'` 为空
   （已知例外：发生过运行中主动接管时，旧执行体所在副本会留下若干 `context canceled` 的
   `SQL error` ERROR 行，见 argus-service#375，巡检时按任务 ID 区分）。

2026-12-28 升级 v10.4.1 即按此序列执行（新增 `exec_events` 表与 `side_effects.epoch` 列，47→48 张表）。
2026-12-29 升级 v10.5.1 同序列（新增 `finding_feedbacks` 表，48→49 张表）。

## 关键口径

- **镜像（2026-12-29 起）**：后端 `ghcr.io/yi-nology/argus:v10.5.1`、前端
  `ghcr.io/yi-nology/argus-frontend:sha-5b42a9e`（公开包，节点 kubelet 可直拉；
  `argus-service` 仓的 sha tag 是私有包 403，勿混用）
- **Zeus OIDC SSO（2026-12-23 启用）**：`argus-config` 配 `ARGUS_SSO_PROVIDER=oidc`、
  issuer `https://zeus.10.10.10.20.nip.io:30743`、回调
  `http://10.10.10.20:30897/api/auth/sso/callback`；`argus-secret` 存
  `ARGUS_SSO_CLIENT_SECRET`（与 Zeus `zeus_user.sso_client` 的 `argus` 行一致）。
  Zeus 为自签 HTTPS：同命名空间需有 `argus-ca` ConfigMap（`ca.crt` = 系统根 +
  内部 CA 组合包，可从 `fuxi/fuxi-ca` 复制），Deployment 挂到 `/etc/argus-ca` 并设
  `SSL_CERT_FILE=/etc/argus-ca/ca.crt`。存量本地特权账号需显式绑定：
  `kubectl -n argus-rpi5 exec deploy/argus -- /app/argus admin bind-sso --user admin --issuer https://zeus.10.10.10.20.nip.io:30743 --subject 1`
- **⚠️ 禁止 hostPath 换芯覆盖 `/app/argus`**：历史 live 部署曾用
  hostPath `bin` 挂载 `/app/argus` 实现热换芯；该挂载会覆盖镜像内二进制，
  导致升级镜像后 `/version` 仍报旧版本（2026-12-08 V12 升级踩坑已移除）。
  升级只走「迁移 Job → set image → rollout」，不要挂载宿主二进制。
- **LLM**：OPENAI_BASE_URL=https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1（sk-sp- 前缀套餐密钥须配套 Token Plan 专属 Base URL，通用 dashscope 域名会 401）
- **模型**：kimi-k2.7-code（团队版多模型池，实测可用；ARGUS_MODEL_CONTEXT_TOKENS=262144）
- **NodePort 30897** 避让 30898（fuxi DNAT 占用）/30899（43 后端）
- **静态超管 token**：`argus-secret` 的 `ARGUS_APITOKEN` **整个值就是 token**（没有 `token:scope` 之类的
  结构，服务端对全值做常量时间比较）。调用接管/控制面接口时只在进程内注入
  `Authorization: Bearer …`；脚本与日志不得输出该值或其任何子串，要留痕只记长度。
- 旧 NFS PV argus-rpi5-data-pv（Retain）与裸机 /opt/argus/data sqlite 为回滚锚
- postgres 镜像：k3s 镜像链（docker.1ms.run）；ctr 不走镜像链（须 crictl/kubelet）
