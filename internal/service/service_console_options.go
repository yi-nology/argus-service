// service_console_options.go —— GET /console/options 聚合词表（v8.7.0 控制台
// 可用性迭代）：前端坐标选择器/类型下拉的单源数据面。
//
// 组成四件，全读词表单源，零新表：
//   - platforms：config.SupportedPlatforms（SDK 注册后端全集，防漂移测试钉）
//   - kinds：API 可建类型全集（kindIDLTable 派生，IDL 数值码 wire 直用）
//   - statuses：storage.AllTaskStatuses()（word_tables 门禁单源）
//   - repos：Store.ListTenantRepos 登记面 + 行过滤（租户谓词 + AuthorizeRowFilter，
//     同 statsOverview 先例——tenant_repos 是全租户注册表，store 方法刻意
//     WithoutScope，租户维度必须在 service 层收口）
package service

import (
	"context"
	"net/http"
	"slices"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// ConsoleOptions 控制台选项聚合（read 档；repos 行过滤同 statsOverview）。
func (s *Service) ConsoleOptions(ctx context.Context) (map[string]any, int) {
	rows, err := s.Store.ListTenantRepos(ctx)
	if err != nil {
		s.log().Error("argus.console_options.repos_failed", "error", err.Error())
		return nil, http.StatusInternalServerError
	}
	caller := tenant.FromContext(ctx)
	filter := s.AuthorizeRowFilter(ctx)
	// v9.7.0：租户平台准入集合一次算出——repos 行过滤与 deployed_platforms
	// 同一判据（profile 强制 > 显式开关 > 基线快照）。
	access := platformAccessSet(s, ctx)
	// 选择器 = tenant_repos 登记面 ∪ 任务表实际出现过的仓库（控制台实测登记面
	// 仅 6 条、统计面 30+ 仓；只读登记面会让大量活跃仓库无法在筛选器选到）。
	// 两源统一过租户/token 约束/平台准入三道闸并去重，保持确定性排序。
	taskRepos, err := storage.ListTaskRepos(ctx, s.Store)
	if err != nil {
		s.log().Error("argus.console_options.task_repos_failed", "error", err.Error())
		return nil, http.StatusInternalServerError
	}
	type repoKey struct{ platform, owner, repo string }
	seen := make(map[repoKey]bool, len(rows)+len(taskRepos))
	repos := make([]argus.RepoOption, 0, len(rows)+len(taskRepos))
	addRepo := func(platform, owner, repo string) {
		if filter != nil && !filter(platform, owner, repo) {
			return // 静态 token 仓库约束，同 statsOverview 行过滤
		}
		if !access[platform] {
			return // 平台未对该租户启用（下拉开不出，直连 API 也会被建任务准入拒绝）
		}
		k := repoKey{platform, owner, repo}
		if seen[k] {
			return
		}
		seen[k] = true
		repos = append(repos, argus.RepoOption{Platform: platform, Owner: owner, Repo: repo})
	}
	for _, r := range rows {
		if tenant.Normalize(r.TenantID) != caller {
			continue // 跨租户仓库名不透出（tenant_repos 是全租户表，store 刻意 WithoutScope）
		}
		addRepo(r.Platform, r.Owner, r.Repo)
	}
	for _, r := range taskRepos {
		addRepo(r.Platform, r.Owner, r.Repo) // 任务查询已由租户/软删作用域收口
	}
	slices.SortFunc(repos, func(a, b argus.RepoOption) int {
		if a.Platform != b.Platform {
			return strings.Compare(a.Platform, b.Platform)
		}
		if a.Owner != b.Owner {
			return strings.Compare(a.Owner, b.Owner)
		}
		return strings.Compare(a.Repo, b.Repo)
	})
	return map[string]any{
		"platforms": config.SupportedPlatforms,
		// deployed_platforms：本部署真实装配面 ∩ 当前租户准入（Cfg.Platforms
		// 有名字且有凭证——与 requirePlatform 同判据）。platforms 是 SDK 注册
		// 全集（防漂移契约钉），前端表单默认值应取本字段首个，否则默认落在
		// 未装配/未启用平台上，创建/查询必然被平台准入拒绝。
		"deployed_platforms": deployedPlatforms(s, ctx, access),
		"kinds":              consoleKindOptions(),
		"statuses":           storage.AllTaskStatuses(),
		"repos":              repos,
	}, http.StatusOK
}

// deployedPlatforms 本部署装配且有凭证、且当前租户可用的平台名
// （SupportedPlatforms 序，稳定序；管理面标记 is_default 的平台排首位——
// 新建审查表单缺省取 deployed_platforms[0]）。
func deployedPlatforms(s *Service, ctx context.Context, access map[string]bool) []string {
	out := make([]string, 0, len(s.Cfg.PlatformKeys()))
	def := ""
	for _, name := range config.SupportedPlatforms {
		if !access[name] {
			continue
		}
		if _, _, ok := s.requirePlatform(name); ok {
			out = append(out, name)
		}
	}
	// is_default 前置（实例账户单一默认；env 装配无此语义）。
	if rows, err := s.Store.ListPlatformAccounts(ctx); err == nil {
		for _, r := range rows {
			if r.IsDefault && r.Key != "" {
				def = r.Key
				break
			}
		}
	}
	if def != "" {
		for i, n := range out {
			if n == def {
				out = append(append([]string{def}, out[:i]...), out[i+1:]...)
				break
			}
		}
	}
	return out
}

// consoleKindOptions 任务类型选项（kindIDLTable 派生，按 IDL 数值升序）。
func consoleKindOptions() []argus.KindOption {
	vals := make([]int, 0, len(kindIDLTable))
	byVal := make(map[int]string, len(kindIDLTable))
	for k, name := range kindIDLTable {
		vals = append(vals, int(k))
		byVal[int(k)] = name
	}
	slices.Sort(vals)
	out := make([]argus.KindOption, 0, len(vals))
	for _, v := range vals {
		out = append(out, argus.KindOption{Value: argus.TaskKind(v), Name: byVal[v]})
	}
	return out
}
