// service_findings_attribution.go —— G3 人工归因入口：处置归因的人工显式面。
//
// 自动归因（storage.ReconcileAfterRound）是保守推断——「文件被改 + 本轮未复现
// → addressed」，漏归因可接受、误归因不可接受。人工结论更权威：管理员按短码
// 显式标记 ignored / addressed，覆盖自动推断（人比推断权威，见 markPrintResolution）。
//
// 写面纪律与 /findings/suppress 同族：admin scope 二次判定 + 仓库授权
// （信任边界操作，fail-closed：ctx 无 scope 一律拒）。
package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"github.com/oagentkit/obs/audit"
	mw "github.com/oekit/middleware"
)

// attributionBody POST /findings/:fp/{ignore,addressed} 的请求体（fp 走路径）。
type attributionBody struct {
	Platform string `json:"platform"`
	Owner    string `json:"owner"`
	Repo     string `json:"repo"`
	Number   string `json:"number"`
}

// validateAttributionInput 归因写面入参校验（与 suppressFindingScoped 同纪律：
// 路径安全 + number 纯数字 + fp 短码形态）。
func validateAttributionInput(platform, owner, repo, number, fp string) error {
	if owner == "" || repo == "" {
		return errors.New("owner/repo 不能为空")
	}
	if !isPlatformPath(owner) || !isPlatformPath(repo) {
		return errors.New("owner/repo 含非法字符")
	}
	if !isDigits(number) || len(number) > 10 {
		return errors.New("number 必须为纯数字 PR 序号")
	}
	if len(fp) < 6 || len(fp) > 64 {
		return errors.New("fp 须为报告中的指纹短码（6-64 位十六进制）")
	}
	return nil
}

// authorizeAttribution 归因写面授权（admin scope + 仓库授权，fail-closed）。
func authorizeAttribution(s *Service, ctx context.Context, platform, owner, repo string) error {
	if ScopeFromContext(ctx) != "admin" {
		return fmt.Errorf("人工归因需 admin 档 token（处置归因是信任边界写操作，scope 透传二次判定），当前档位不足")
	}
	if !s.repoAllowedFor(ctx, platform, owner, repo) {
		return errors.New(errRepoDenied)
	}
	return nil
}

// MarkFindingIgnored 人工归因「忽略」（G3）：短码解析入库意见 → 置
// resolution=ignored（不再参与降噪与报告呈现）。返回 matched/fingerprint。
func (s *Service) MarkFindingIgnored(ctx context.Context, platform, owner, repo, number, fp string) (map[string]any, error) {
	if err := authorizeAttribution(s, ctx, platform, owner, repo); err != nil {
		return nil, err
	}
	if err := validateAttributionInput(platform, owner, repo, number, fp); err != nil {
		return nil, err
	}
	matched, err := s.Store.MarkPrintIgnored(ctx, platform, owner, repo, number, fp)
	if err != nil {
		return nil, fmt.Errorf("归因写入失败: %w", err)
	}
	if !matched {
		return nil, fmt.Errorf("指纹短码未匹配到意见（fp=%s）", fp)
	}
	s.auditAttribution(ctx, "finding.ignored", platform, owner, repo, number, fp)
	return map[string]any{"matched": true, "fingerprint": fp, "resolution": "ignored"}, nil
}

// MarkFindingAddressed 人工归因「已修复/采纳」（G3）：短码解析 → 置
// resolution=addressed（区别于自动归因：人工结论无保守推断）。
func (s *Service) MarkFindingAddressed(ctx context.Context, platform, owner, repo, number, fp string) (map[string]any, error) {
	if err := authorizeAttribution(s, ctx, platform, owner, repo); err != nil {
		return nil, err
	}
	if err := validateAttributionInput(platform, owner, repo, number, fp); err != nil {
		return nil, err
	}
	matched, err := s.Store.MarkPrintAddressedManual(ctx, platform, owner, repo, number, fp)
	if err != nil {
		return nil, fmt.Errorf("归因写入失败: %w", err)
	}
	if !matched {
		return nil, fmt.Errorf("指纹短码未匹配到意见（fp=%s）", fp)
	}
	s.auditAttribution(ctx, "finding.addressed", platform, owner, repo, number, fp)
	return map[string]any{"matched": true, "fingerprint": fp, "resolution": "addressed"}, nil
}

// auditAttribution 人工归因审计留痕（处置归因是可审计动作，与 verdict 同档；
// Logger.Log 对 nil receiver no-op，免判空）。
func (s *Service) auditAttribution(ctx context.Context, action, platform, owner, repo, number, fp string) {
	s.Audit.Log(audit.Action(action), "platform", platform, "owner", owner, "repo", repo,
		"number", number, "fp", fp, "token_fp", TokenFPFromContext(ctx))
}

// RegisterFindingsAttributionRoutes 手挂 G3 人工归因写面（与 G4/D4/G5 手挂面
// 同档——IDL 生成之外的追平业界新增路由）：
//
//	POST /findings/:fp/ignore      body {platform,owner,repo,number}
//	POST /findings/:fp/addressed    body {platform,owner,repo,number}
func RegisterFindingsAttributionRoutes(h *server.Hertz, s *Service) {
	auth := s.BearerMiddleware()
	post := func(action string, mark func(context.Context, string, string, string, string, string) (map[string]any, error)) app.HandlerFunc {
		return func(ctx context.Context, c *app.RequestContext) {
			var body attributionBody
			if err := c.BindAndValidate(&body); err != nil {
				mw.ErrorResp(c, consts.StatusBadRequest, "请求体校验失败: "+err.Error())
				return
			}
			resp, err := mark(ctx, body.Platform, body.Owner, body.Repo, body.Number, c.Param("fp"))
			if err != nil {
				status := consts.StatusBadRequest
				if strings.Contains(err.Error(), "admin") || strings.Contains(err.Error(), errRepoDenied) {
					status = consts.StatusForbidden
				}
				mw.ErrorResp(c, status, err.Error())
				return
			}
			mw.SuccessRespMsg(c, resp, action+" 已生效")
		}
	}
	h.POST("/findings/:fp/ignore", auth, post("忽略", s.MarkFindingIgnored))
	h.POST("/findings/:fp/addressed", auth, post("已修复", s.MarkFindingAddressed))
}
