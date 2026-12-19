// store_repo_coords.go —— 仓库坐标查询面（控制台仓库选择器数据源）。

package storage

import "context"

// RepoCoord 任务表实际出现过的仓库坐标（去重）。
type RepoCoord struct {
	Platform string
	Owner    string
	Repo     string
}

// ListTaskRepos 返回当前租户/软删作用域内任务表出现过的去重仓库坐标。
// 供控制台仓库选择器补齐 tenant_repos 登记面之外的实际活跃仓库。
// 包级函数（非 Store 方法）：Store 已触 god-object 方法数阈值，新增查询面不再扩大其方法集。
func ListTaskRepos(ctx context.Context, s *Store) ([]RepoCoord, error) {
	var out []RepoCoord
	err := s.quietDB().WithContext(ctx).Model(&Task{}).
		Distinct("platform", "owner", "repo").
		Where("platform <> '' AND owner <> '' AND repo <> ''").
		Order("platform, owner, repo").
		Find(&out).Error
	return out, err
}
