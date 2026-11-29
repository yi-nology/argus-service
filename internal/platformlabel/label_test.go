// label_test.go —— commit 级批准贴标行为测试（G8）。

package platformlabel

import (
	"context"
	"errors"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
)

// fakeLabeler 内存版窄接口实现，记录调用。
type fakeLabeler struct {
	have    map[string]bool // label name → 是否在
	adds    [][]string
	removes []string
	listErr error
}

func (f *fakeLabeler) AddIssueLabels(_ context.Context, _, _, _ string, labels []string) error {
	f.adds = append(f.adds, labels)
	for _, l := range labels {
		f.have[l] = true
	}
	return nil
}

func (f *fakeLabeler) RemoveIssueLabel(_ context.Context, _, _, _ string, name string) error {
	f.removes = append(f.removes, name)
	delete(f.have, name)
	return nil
}

func (f *fakeLabeler) ListIssueLabels(_ context.Context, _, _ string) ([]*model.IssueLabel, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := []*model.IssueLabel{}
	for name := range f.have {
		out = append(out, &model.IssueLabel{Name: name})
	}
	return out, nil
}

var pr = PRCoords{Owner: "acme", Repo: "app", Number: "7"}

// TestSetApprovedLifecycle 贴标/摘标生命周期 + 幂等。
func TestSetApprovedLifecycle(t *testing.T) {
	f := &fakeLabeler{have: map[string]bool{}}
	ctx := context.Background()

	// 未批准时贴标 → 应加
	if err := SetApproved(ctx, f, pr, true); err != nil {
		t.Fatal(err)
	}
	if len(f.adds) != 1 || f.adds[0][0] != ApprovedLabel {
		t.Fatalf("应贴 %q，got %v", ApprovedLabel, f.adds)
	}
	// 已存在再贴 → 幂等 no-op
	if err := SetApproved(ctx, f, pr, true); err != nil {
		t.Fatal(err)
	}
	if len(f.adds) != 1 {
		t.Fatalf("重复贴标应 no-op，adds=%d", len(f.adds))
	}
	// 批准撤回 → 摘
	if err := SetApproved(ctx, f, pr, false); err != nil {
		t.Fatal(err)
	}
	if len(f.removes) != 1 || f.removes[0] != ApprovedLabel {
		t.Fatalf("应摘 %q，got %v", ApprovedLabel, f.removes)
	}
	// 已不在再摘 → 幂等 no-op
	if err := SetApproved(ctx, f, pr, false); err != nil {
		t.Fatal(err)
	}
	if len(f.removes) != 1 {
		t.Fatalf("重复摘标应 no-op，removes=%d", len(f.removes))
	}
}

// TestSetApprovedNilSafe nil 平台能力与查询失败都不该炸（观测面，不是安全面）。
func TestSetApprovedNilSafe(t *testing.T) {
	ctx := context.Background()
	if err := SetApproved(ctx, nil, pr, true); err != nil {
		t.Fatalf("nil labeler 应 no-op，got %v", err)
	}
	f := &fakeLabeler{have: map[string]bool{}, listErr: errors.New("平台抖动")}
	if err := SetApproved(ctx, f, pr, true); err == nil {
		t.Fatal("list 失败应上抛（调用方留痕）")
	}
	// HasApprovedLabel 同款
	if ok, err := HasApprovedLabel(ctx, nil, pr); ok || err != nil {
		t.Fatalf("nil labeler 应 (false,nil)，got (%v,%v)", ok, err)
	}
}

// TestHasApprovedLabel 大小写不敏感命中。
func TestHasApprovedLabel(t *testing.T) {
	f := &fakeLabeler{have: map[string]bool{"ARGUS/APPROVED": true}}
	ok, err := HasApprovedLabel(context.Background(), f, pr)
	if err != nil || !ok {
		t.Fatalf("应大小写不敏感命中，got (%v,%v)", ok, err)
	}
}
