// comment_resolver_tenant_test.go —— #312 对账路径租户还原：进程级 ticker 的 ctx
// 不带租户，评论作者校验需按 Resource 租户前缀还原 ctx 再查。

package effect

import (
	"context"
	"testing"

	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

type tenantRecordingFinder struct {
	taskTenants     []string
	decisionTenants []string
}

func (f *tenantRecordingFinder) FindTaskComment(ctx context.Context, _, _, _, _, _, _ string) (int64, bool, error) {
	f.taskTenants = append(f.taskTenants, tenant.FromContext(ctx))
	return 5, true, nil
}

func (f *tenantRecordingFinder) FindDecisionComment(ctx context.Context, _, _, _, _, _, _ string) (int64, bool, error) {
	f.decisionTenants = append(f.decisionTenants, tenant.FromContext(ctx))
	return 6, true, nil
}

func TestCommentResolverRestoresResourceTenantIntoQueryCtx(t *testing.T) {
	f := &tenantRecordingFinder{}
	r := NewCommentResolver(f)

	if _, ok, err := r.Resolve(context.Background(), storage.UncertainSideEffect{
		Key: "comment:summary:t-1:sha-1", Resource: "tenant-a/pr:gitea:acme/app#7",
	}); err != nil || !ok {
		t.Fatalf("tenant-a summary Resolve = ok:%v err:%v", ok, err)
	}
	if _, ok, err := r.Resolve(context.Background(), storage.UncertainSideEffect{
		Key: "comment:decision:t-1:sha-1", Resource: "tenant-b/pr:gitea:acme/app#7",
	}); err != nil || !ok {
		t.Fatalf("tenant-b decision Resolve = ok:%v err:%v", ok, err)
	}
	if _, ok, err := r.Resolve(context.Background(), storage.UncertainSideEffect{
		Key: "comment:summary:t-2:sha-2", Resource: "pr:gitea:acme/app#7", // legacy 无前缀
	}); err != nil || !ok {
		t.Fatalf("legacy summary Resolve = ok:%v err:%v", ok, err)
	}

	if len(f.taskTenants) != 2 || f.taskTenants[0] != "tenant-a" || f.taskTenants[1] != tenant.Default {
		t.Fatalf("任务评论查询 ctx 租户 = %v, want [tenant-a default]", f.taskTenants)
	}
	if len(f.decisionTenants) != 1 || f.decisionTenants[0] != "tenant-b" {
		t.Fatalf("决策评论查询 ctx 租户 = %v, want [tenant-b]", f.decisionTenants)
	}
}
