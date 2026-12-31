// service_impl_reviewbot_dryrun.go —— V12-c Bot Dry Run：复用现有
// Task.DryRun 零副作用语义（分析照跑、结果照存，不回帖/不写 fix 分支）。
//
// 异步契约：返回 dry-run 任务 ID，客户端用既有 GET /tasks/:taskId 轮询；
// 服务端不阻塞 HTTP 等审查完成。
package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

func dryRunReviewBot(s *Service, ctx context.Context, botID, platform, owner, repo, number string) (any, int) {
	if !canManage(ctx) {
		reviewBotAdminDeny(s, ctx, "dry_run", botID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	platform, owner, repo, number = strings.TrimSpace(platform), strings.TrimSpace(owner),
		strings.TrimSpace(repo), strings.TrimSpace(number)
	if platform == "" || owner == "" || repo == "" || number == "" {
		return apiErr("platform/owner/repo/number 不能为空"), http.StatusBadRequest
	}
	rb, err := s.Store.GetReviewBot(ctx, botID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("ReviewBot 不存在"), http.StatusNotFound
		}
		return apiErr("查询 ReviewBot 失败（内部错误）"), http.StatusInternalServerError
	}
	if rb.Status != bot.StatusPublished || rb.CurrentVersion == 0 {
		return apiErr("Bot 尚未发布，请先发布版本再试跑"), http.StatusConflict
	}
	kind := domain.TaskKindCodeReview
	if rb.Role == bot.RoleRequirement {
		kind = domain.TaskKindRequirementCompliance
	}
	override, err := json.Marshal(map[string]any{"bot_id": rb.ID, "version": rb.CurrentVersion})
	if err != nil {
		return apiErr("构造 Bot override 失败（内部错误）"), http.StatusInternalServerError
	}
	resp, status := s.CreateTaskDirect(ctx, kind, platform, owner, repo, number,
		map[string]string{plugin.ArtifactBotOverride: string(override)}, true)
	if status != http.StatusOK {
		return apiErr(createTaskFailMsg(status)), status
	}
	// 同 PR 在飞任务幂等复用会返回既有普通任务（不带 dry_run）：与工作流试跑
	// 对齐，不能把普通任务伪装成 dry-run 结果，明确 409 让调用方稍后重试。
	if resp.Duplicated != nil && *resp.Duplicated {
		return apiErr("该 PR 已有在飞任务（" + resp.Status + "），请等待完成后再试跑"), http.StatusConflict
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewbot.dry_run", "bot_id", rb.ID, "task_id", resp.TaskId,
			"repo", platform+":"+owner+"/"+repo, "number", number)
	}
	return &argus.DryRunReviewBotResponse{
		TaskID: resp.TaskId, Status: resp.Status, DryRun: true,
	}, http.StatusOK
}
