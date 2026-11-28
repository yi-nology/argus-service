// label.go —— commit 级批准贴标（G8）。
//
// 对标 Qodo 的「Qodo approved」：资格门通过时给 PR 贴 `argus/approved`，
// head 一变就摘掉——「本次提交通过了审核」这件事必须**跟着提交走**，不能
// 留在 PR 上被下一个未审的提交继承。
//
// 与「合并资格门」的关系：门是判定，标是公示。两者独立——门每次重算，
// 标是门结果的可视化投影。摘标条件 = 门从通过变为不通过（含 head 变更）。
//
// 降级：平台不支持 labels（或贴标失败）只留痕不阻断——贴标是观测面，
// 不是安全面；安全面仍是资格门本身。重复贴/摘的「已存在/不存在」按 no-op。

// Package platformlabel —— commit 级批准贴标（G8）：argus/approved 跟提交走。
package platformlabel

import (
	"context"
	"strings"

	"github.com/yi-nology/go-git-platform/model"
)

// ApprovedLabel 贴在 PR 上的批准标。名字固定（不带 SHA）——commit 级语义
// 靠「head 变更即摘」实现，而不是把 SHA 编进标签名（那会让标签越堆越多）。
const ApprovedLabel = "argus/approved"

// PRCoords 贴标所需最小坐标。
type PRCoords struct {
	Owner  string
	Repo   string
	Number string
}

// IssueLabeler 平台 label 能力窄接口（go-git-platform IssueManager 子集）。
// 用窄接口而不是整个 Provider：贴标只需要这三件事，其余能力不该泄进来。
type IssueLabeler interface {
	AddIssueLabels(ctx context.Context, owner, repo, number string, labels []string) error
	RemoveIssueLabel(ctx context.Context, owner, repo, number, name string) error
	ListIssueLabels(ctx context.Context, owner, repo string) ([]*model.IssueLabel, error)
}

// SetApproved 按门结果对齐批准标：approved=true 确保标在，false 确保标不在。
// 幂等；返回 error 仅供调用方留痕，不影响业务成败。
func SetApproved(ctx context.Context, p IssueLabeler, pr PRCoords, approved bool) error {
	if p == nil {
		return nil
	}
	have, err := hasLabel(ctx, p, pr)
	if err != nil {
		return err
	}
	switch {
	case approved && !have:
		return p.AddIssueLabels(ctx, pr.Owner, pr.Repo, pr.Number, []string{ApprovedLabel})
	case !approved && have:
		return p.RemoveIssueLabel(ctx, pr.Owner, pr.Repo, pr.Number, ApprovedLabel)
	}
	return nil
}

// HasApprovedLabel 读侧：该 PR 是否已带批准标（观测/对账用）。
func HasApprovedLabel(ctx context.Context, p IssueLabeler, pr PRCoords) (bool, error) {
	if p == nil {
		return false, nil
	}
	return hasLabel(ctx, p, pr)
}

func hasLabel(ctx context.Context, p IssueLabeler, pr PRCoords) (bool, error) {
	labels, err := p.ListIssueLabels(ctx, pr.Owner, pr.Repo)
	if err != nil {
		return false, err
	}
	for _, l := range labels {
		if l != nil && strings.EqualFold(l.Name, ApprovedLabel) {
			return true, nil
		}
	}
	return false, nil
}
