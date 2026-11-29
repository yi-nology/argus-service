// service_webhook_gates.go —— webhook 域管理面的授权门（G4 订阅管理 / D4 载荷
// 读+重放）。判据照抄既有两面，不另立标准：
//   - WebhookManageGate：manage_instance 语义（canManage 同判据）——订阅是实例
//     级配置（URL+签名密钥），写面只给 admin 角色会话或静态 admin token。
//   - WebhookPayloadGate：decide_review 语义（controlPlaneAdmin 同判据）——
//     载荷读/重放是裁定/验证面，maintainer 会话（RoleToScope=admin）可重跑
//     处理逻辑验证修好的解析。
//
// 两者都以 requiredScope 的 admin 档为前提（/controlplane/* 前缀在
// BearerMiddleware 收口），这里只做第二层。

package service

import "context"

// WebhookManageGate 出站订阅管理面（CRUD/启停/死信重投）的授权门。
func WebhookManageGate(ctx context.Context) bool { return canManage(ctx) }

// WebhookPayloadGate 入站载荷读/重放面的授权门（admin 档放行，含 maintainer
// 会话；带仓库约束的 repo_admin 不额外放行——载荷行无仓库归属，属实例级资源）。
func WebhookPayloadGate(ctx context.Context) bool { return controlPlaneAdmin(ctx) }
