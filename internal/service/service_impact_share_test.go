package service

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/impactview"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// TestImpactShareVerifierReturnsTaskTenant 校验器必须按任务租户验签并回传租户，
// 供中间件绑定下游 ctx（非 default 租户 share 页此前按 default 查询 404）。
func TestImpactShareVerifierReturnsTaskTenant(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "share.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctxA := tenant.NewContext(context.Background(), "tenant-a")
	task := storage.NewTask("code_review", "gitea", "acme", "app", "7")
	if err := st.CreateTask(ctxA, task); err != nil {
		t.Fatal(err)
	}
	svc := &Service{Store: st, Cfg: &config.Config{APIToken: "secret"}, Log: logx.Nop()}
	ver := svc.ImpactShareVerifier()
	h := server.New()
	h.GET("/tasks/:taskId/impact", func(ctx context.Context, c *app.RequestContext) {
		if tid, ok := ver(c); ok {
			c.String(http.StatusOK, tid)
		} else {
			c.String(http.StatusUnauthorized, "denied")
		}
	})
	tok := impactview.ImpactShareToken("secret", "tenant-a", task.ID)
	w := ut.PerformRequest(h.Engine, "GET", "/tasks/"+task.ID+"/impact?share="+tok, nil)
	if w.Code != http.StatusOK || w.Body.String() != "tenant-a" {
		t.Fatalf("应返回任务租户 tenant-a: code=%d body=%q", w.Code, w.Body.String())
	}
	// default 租户 legacy/新令牌均不得打开 tenant-a 任务。
	bad := impactview.ImpactShareToken("secret", "default", task.ID)
	w = ut.PerformRequest(h.Engine, "GET", "/tasks/"+task.ID+"/impact?share="+bad, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("跨租户 share 令牌必须拒绝: code=%d body=%q", w.Code, w.Body.String())
	}
}

// TestRepoMapShareVerifierReturnsMappedTenant 仓库地图校验器按坐标映射租户验签并回传。
func TestRepoMapShareVerifierReturnsMappedTenant(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "repomap-share.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.UpsertTenantRepo(context.Background(), storage.TenantRepo{
		TenantID: "tenant-a", Platform: "gitea", Owner: "acme", Repo: "app",
	}); err != nil {
		t.Fatal(err)
	}
	svc := &Service{Store: st, Cfg: &config.Config{APIToken: "secret"}, Log: logx.Nop()}
	ver := svc.RepoMapShareVerifier()
	h := server.New()
	h.GET("/repos/map", func(ctx context.Context, c *app.RequestContext) {
		if tid, ok := ver(c); ok {
			c.String(http.StatusOK, tid)
		} else {
			c.String(http.StatusUnauthorized, "denied")
		}
	})
	tok := impactview.ImpactShareToken("secret", "tenant-a", repoMapShareID("gitea", "acme", "app"))
	w := ut.PerformRequest(h.Engine, "GET", "/repos/map?platform=gitea&owner=acme&repo=app&share="+tok, nil)
	if w.Code != http.StatusOK || w.Body.String() != "tenant-a" {
		t.Fatalf("应返回映射租户 tenant-a: code=%d body=%q", w.Code, w.Body.String())
	}
}
