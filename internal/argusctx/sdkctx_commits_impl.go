package argusctx

import (
	"context"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// prCommitsFetchCap 提交列表单次拉取上限（#209 评审上下文有界性）。
const prCommitsFetchCap = 50

// PRCommits 列 MR 提交列表（#209 评审上下文：提交标题/作者/时间）：优先 PR 提交
// 接口（ChangeRequestManager.ListCRCommits），为空/失败回退按 head 分支列提交
// （CommitManager.ListCommits，PerPage=50）。两者皆失败返回 nil（best-effort，
// 调用方静默降级——无提交能力平台不阻塞审查）。
func (s *SDKCtx) PRCommits(ctx context.Context, platform, owner, repo, number, branch string) ([]*model.CRCommit, error) {
	items, err := callIface(s, ctx, platform, "ChangeRequestManager",
		func(ctx context.Context, cm provider.ChangeRequestManager) ([]*model.CRCommit, error) {
			return cm.ListCRCommits(ctx, owner, repo, number)
		})
	if err == nil && len(items) > 0 {
		return items, nil
	}
	if branch == "" {
		return items, err
	}
	list, lerr := callIface(s, ctx, platform, "CommitManager",
		func(ctx context.Context, cm provider.CommitManager) ([]*model.CommitInfo, error) {
			return cm.ListCommits(ctx, owner, repo,
				provider.ListCommitsOptions{Page: 1, PerPage: prCommitsFetchCap, Branch: branch})
		})
	if lerr != nil {
		return items, err
	}
	out := make([]*model.CRCommit, 0, len(list))
	for _, c := range list {
		if c == nil {
			continue
		}
		out = append(out, &model.CRCommit{SHA: c.SHA, Message: c.Message, Author: c.Author, CreatedAt: c.CreatedAt})
	}
	return out, nil
}
