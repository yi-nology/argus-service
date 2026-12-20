// middleware_share_test.go —— share 中间件租户 ctx 绑定回归：
// share 校验器返回租户后，中间件必须以该租户构造 ctx 并 c.Next 传递；
// 否则非 default 租户任务的 share 页在下游按 default 租户查询而 404。
package argus

import (
	"context"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/yi-nology/argus/internal/tenant"
)

func TestShareMiddlewareBindsTenantContext(t *testing.T) {
	oldI, oldR := SetImpactShare, SetRepoMapShare
	t.Cleanup(func() { SetImpactShare, SetRepoMapShare = oldI, oldR })

	SetImpactShare = func(*app.RequestContext) (string, bool) { return "tenant-a", true }
	SetRepoMapShare = func(*app.RequestContext) (string, bool) { return "tenant-b", true }

	echoTenant := func(ctx context.Context, c *app.RequestContext) {
		c.String(200, tenant.FromContext(ctx))
	}
	h := server.New()
	h.GET("/tasks/:taskId/impact", append(_taskimpactMw(), echoTenant)...)
	h.GET("/repos/map", append(_repomapMw(), echoTenant)...)

	w := ut.PerformRequest(h.Engine, "GET", "/tasks/t1/impact?share=x", nil)
	if w.Code != 200 || w.Body.String() != "tenant-a" {
		t.Fatalf("impact share 应把租户写入下游 ctx: code=%d body=%q", w.Code, w.Body.String())
	}
	w = ut.PerformRequest(h.Engine, "GET", "/repos/map?platform=gitea&owner=o&repo=r&share=x", nil)
	if w.Code != 200 || w.Body.String() != "tenant-b" {
		t.Fatalf("repomap share 应把租户写入下游 ctx: code=%d body=%q", w.Code, w.Body.String())
	}
}

func TestShareMiddlewareFallsBackToAuthWhenTokenInvalid(t *testing.T) {
	oldI, oldAuth := SetImpactShare, SetAuth
	t.Cleanup(func() { SetImpactShare, SetAuth = oldI, oldAuth })
	SetImpactShare = func(*app.RequestContext) (string, bool) { return "", false }
	SetAuth = nil // fail-closed：无效 share 必须回落未装配鉴权拒绝，不得匿名放行
	h := server.New()
	h.GET("/tasks/:taskId/impact", append(_taskimpactMw(), func(ctx context.Context, c *app.RequestContext) {
		t.Fatal("invalid share must not reach handler")
	})...)
	w := ut.PerformRequest(h.Engine, "GET", "/tasks/t1/impact?share=bad", nil)
	if w.Code != 503 {
		t.Fatalf("invalid share 应回落 fail-closed auth 503, got %d", w.Code)
	}
}
