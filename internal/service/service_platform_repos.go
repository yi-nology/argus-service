// service_platform_repos.go —— 平台仓库发现面（v9.3.0「平台账户→仓库发现」关联批）：
// 平台账户凭据 → SDK ListRepos 拉平台侧可访问仓库 → 投影白名单视图；
// 选中批量登记 tenant_repos 路由表（「先选仓库」下拉随使用增长）。
// /platforms 管理面同族能力：手挂路由 + admin canManage 同门，learnings/platforms
// 同判据不进 IDL；对外契约产物 = docs/api/openapi.yaml 后续 custom 段收录。

package service

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/oagentkit/guardx/logredact"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// platformRepoFetchCap 单次拉取/单批登记帽（大账户风暴防护——GitHub 账户可挂
// 千仓，200 条对「发起审查」选仓场景足够，超出走 owner 精确过滤）。
const platformRepoFetchCap = 200

// PlatformRepoView 平台侧仓库视图（投影白名单：坐标+元数据位；不透出 clone
// URL/权限面——列表面只服务「选仓发起审查」场景）。
type PlatformRepoView struct {
	Platform      string `json:"platform"`
	Owner         string `json:"owner"`
	Repo          string `json:"repo"`
	FullName      string `json:"full_name"`
	Description   string `json:"description,omitempty"`
	DefaultBranch string `json:"default_branch,omitempty"`
	Private       bool   `json:"private"`
	Archived      bool   `json:"archived"`
}

// RegisterReposInput POST /console/platform-repos:register 写入面（批量登记）。
type RegisterReposInput struct {
	Platform string            `json:"platform"`
	Repos    []PlatformRepoRef `json:"repos"`
}

// PlatformRepoRef 坐标条目。
type PlatformRepoRef struct {
	Owner string `json:"owner"`
	Repo  string `json:"repo"`
}

func platformRepoView(r *model.PlatformRepo) PlatformRepoView {
	return PlatformRepoView{
		Platform:      string(r.Platform),
		Owner:         r.Owner,
		Repo:          r.Name,
		FullName:      r.FullName,
		Description:   r.Description,
		DefaultBranch: r.DefaultBranch,
		Private:       r.Private,
		Archived:      r.Archived,
	}
}

// ListPlatformRepos GET /console/platform-repos?platform=gitlab：
// 平台账户凭据拉平台侧可访问仓库（admin canManage，与 /platforms 同门）。
func (s *Service) ListPlatformRepos(ctx context.Context, platform string) (map[string]any, int) {
	return platformReposList(s, ctx, platform)
}

func platformReposList(s *Service, ctx context.Context, platform string) (map[string]any, int) {
	if !canManage(ctx) {
		return map[string]any{"error": "仅 admin 角色可拉取平台仓库"}, http.StatusForbidden
	}
	platform = strings.ToLower(strings.TrimSpace(platform))
	if !platformKeyValid(platform) {
		return map[string]any{"error": "未知平台：" + platform}, http.StatusBadRequest
	}
	if s.SDK == nil {
		return map[string]any{"error": "SDK 未装配"}, http.StatusServiceUnavailable
	}
	// 租户维度（2026-12-05 审计）：用 ProviderFor 而非全局 Provider——配了
	// 租户自有凭据时只列该租户可见仓库；未配则按继承语义回落全局（部署选择）。
	p, err := s.SDK.ProviderFor(ctx, platform)
	if err != nil {
		return map[string]any{"error": "平台未装配：" + logredact.Redact(err.Error())}, http.StatusNotFound
	}

	// 分页拉全（帽 200）：per_page=100 × 2 页覆盖选仓场景。
	views := make([]PlatformRepoView, 0, 64)
	seen := make(map[string]struct{}, 64)
	for page := 1; page <= 2; page++ {
		rows, err := p.ListRepos(ctx, provider.ListRepoOptions{Page: page, PerPage: 100})
		if err != nil {
			s.log().Warn("argus.platform_repos.list_failed", "platform", platform,
				"error", logredact.Redact(err.Error()))
			return map[string]any{"error": "平台仓库拉取失败：" + logredact.Redact(err.Error())}, http.StatusBadGateway
		}
		for _, r := range rows {
			if r == nil || r.Owner == "" || r.Name == "" {
				continue
			}
			key := strings.ToLower(r.Owner) + "/" + strings.ToLower(r.Name)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			views = append(views, platformRepoView(r))
		}
		if len(rows) < 100 {
			break
		}
	}

	// token 仓库约束过滤（platform:owner/repo 精确或 /* 前缀，同 repo_guard 判据）。
	if pattern := TokenReposFromContext(ctx); pattern != "" {
		kept := views[:0]
		for _, v := range views {
			target := v.Platform + ":" + v.Owner + "/" + v.Repo
			for _, entry := range strings.Split(pattern, ",") {
				if matchRepoPattern(strings.TrimSpace(entry), target) {
					kept = append(kept, v)
					break
				}
			}
		}
		views = kept
	}

	sort.Slice(views, func(i, j int) bool {
		if views[i].Owner != views[j].Owner {
			return views[i].Owner < views[j].Owner
		}
		return views[i].Repo < views[j].Repo
	})
	return map[string]any{"platform": platform, "repos": views, "total": len(views)}, http.StatusOK
}

// RegisterPlatformRepos POST /console/platform-repos:register：批量登记
// tenant_repos 路由表（admin canManage；登记即独占——同坐标换租户=覆盖，
// storage.UpsertTenantRepo 语义）。租户归属 = 当前请求租户（tenant.FromContext，
// 静态 token = default 租户）。
func (s *Service) RegisterPlatformRepos(ctx context.Context, in RegisterReposInput) (map[string]any, int) {
	return platformReposRegister(s, ctx, in)
}

func platformReposRegister(s *Service, ctx context.Context, in RegisterReposInput) (map[string]any, int) {
	if !canManage(ctx) {
		return map[string]any{"error": "仅 admin 角色可登记仓库"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	platform := strings.ToLower(strings.TrimSpace(in.Platform))
	if !platformKeyValid(platform) {
		return map[string]any{"error": "未知平台：" + platform}, http.StatusBadRequest
	}
	if len(in.Repos) == 0 {
		return map[string]any{"error": "repos 为空"}, http.StatusBadRequest
	}
	if len(in.Repos) > platformRepoFetchCap {
		return map[string]any{"error": fmt.Sprintf("单批登记上限 %d 条", platformRepoFetchCap)}, http.StatusBadRequest
	}
	tenantID := tenant.FromContext(ctx)
	instanceAdmin := canManageInstance(ctx)
	registered, conflicts := 0, 0
	for _, ref := range in.Repos {
		owner := strings.TrimSpace(ref.Owner)
		repo := strings.TrimSpace(ref.Repo)
		if owner == "" || repo == "" {
			continue
		}
		// 归属保护（2026-12-05 审计）：同坐标换租户=覆盖是控制面实例主权，
		// 不能让租户 admin 抢走其他租户已登记的仓库（可劫持 webhook 事件路由）。
		if tid, mapped := s.Store.ResolveTenantRepo(ctx, platform, owner, repo); mapped &&
			tid != tenantID && !instanceAdmin {
			conflicts++
			s.log().Warn("argus.platform_repos.owner_conflict", "platform", platform,
				"owner", owner, "repo", repo, "tenant", tenantID)
			continue
		}
		row := storage.TenantRepo{
			TenantID: tenantID,
			Platform: platform,
			Owner:    owner,
			Repo:     repo,
		}
		if err := s.Store.UpsertTenantRepo(ctx, row); err != nil {
			s.log().Warn("argus.platform_repos.register_failed", "platform", platform,
				"owner", owner, "repo", repo, "error", err.Error())
			continue
		}
		registered++
	}
	out := map[string]any{"registered": registered, "tenant": tenantID}
	if conflicts > 0 {
		out["conflicts"] = conflicts
		out["error"] = fmt.Sprintf("%d 个仓库已归属其他租户，未覆盖（实例管理员可改派）", conflicts)
	}
	return out, http.StatusOK
}
