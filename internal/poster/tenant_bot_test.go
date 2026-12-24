// tenant_bot_test.go —— #312 回归：租户自定义 bot 身份下总结/决策扫描与对账
// 作者校验必须按 ctx 租户解析（BotUsernameFor），不得用全局 BotUsername。

package poster

import (
	"context"
	"testing"

	"github.com/yi-nology/go-git-platform/model"

	"github.com/yi-nology/argus/internal/tenant"
)

func tenantBotPoster(t *testing.T, fp *fakePlatform) *Poster {
	t.Helper()
	p, _ := newTestPoster(t, fp)
	p.BotUsername = "argus-bot"
	p.BotUsernameFor = func(ctx context.Context) string {
		if tenant.FromContext(ctx) == "tenant-a" {
			return "bot-a"
		}
		return "argus-bot"
	}
	return p
}

func TestTenantBotSummaryAndDecisionScanUseTenantIdentity(t *testing.T) {
	fp := newFakePlatform()
	fp.comments = []*model.IssueComment{
		{ID: 20, Body: "<!-- argus:report task_id=t-s head=sha-1 ver=v1 -->\n全局 bot 报告", Author: &model.CRUser{Username: "argus-bot"}},
		{ID: 21, Body: "<!-- argus:report task_id=t-s head=sha-1 ver=v1 -->\n租户 bot 报告", Author: &model.CRUser{Username: "bot-a"}},
		{ID: 30, Body: "<!-- argus:decision task_id=t-d head=sha-1 -->\n全局简报", Author: &model.CRUser{Username: "argus-bot"}},
		{ID: 31, Body: "<!-- argus:decision task_id=t-d head=sha-1 -->\n租户简报", Author: &model.CRUser{Username: "bot-a"}},
	}
	p := tenantBotPoster(t, fp)
	tctx := tenant.NewContext(context.Background(), "tenant-a")

	id, err := p.postSummaryFor(tctx, "", mkPR(), "## 租户报告更新")
	if err != nil || id != 21 {
		t.Fatalf("tenant-a 总结扫描应命中 bot-a 评论: id=%d err=%v", id, err)
	}
	if _, hit := fp.updated[20]; hit {
		t.Fatal("tenant-a 不应更新全局 bot 的评论 20")
	}

	did, err := p.postDecisionFor(tctx, "t-d", mkPR(), "简报更新")
	if err != nil || did != 31 {
		t.Fatalf("tenant-a 决策扫描应命中 bot-a 评论: id=%d err=%v", did, err)
	}
	if _, hit := fp.updated[30]; hit {
		t.Fatal("tenant-a 不应更新全局 bot 的决策评论 30")
	}

	// 反向：无租户/默认 ctx 下只认全局 bot，不把租户 bot 评论误当本租户评论。
	did, err = p.postDecisionFor(context.Background(), "t-d", mkPR(), "默认租户简报")
	if err != nil || did != 30 {
		t.Fatalf("default 决策扫描应命中全局 bot 评论: id=%d err=%v", did, err)
	}
	id, err = p.postSummaryFor(context.Background(), "", mkPR(), "## 默认租户报告")
	if err != nil || id != 20 {
		t.Fatalf("default 总结扫描应命中全局 bot 评论: id=%d err=%v", id, err)
	}
}

func TestTenantBotFindCommentAuthorCheck(t *testing.T) {
	fp := newFakePlatform()
	fp.comments = []*model.IssueComment{
		{ID: 1, Body: "<!-- argus:report task_id=t-1 head=sha-1 ver=v1 -->", Author: &model.CRUser{Username: "bot-a"}},
		{ID: 2, Body: "<!-- argus:report task_id=t-1 head=sha-1 ver=v1 -->", Author: &model.CRUser{Username: "argus-bot"}},
		{ID: 3, Body: "<!-- argus:decision task_id=t-1 head=sha-1 -->", Author: &model.CRUser{Username: "bot-a"}},
		{ID: 4, Body: "<!-- argus:decision task_id=t-1 head=sha-1 -->", Author: &model.CRUser{Username: "argus-bot"}},
		// 全局 bot 在租户评论里伪造不了租户 bot 身份：作者是 attacker 的一律不认。
		{ID: 5, Body: "<!-- argus:report task_id=t-1 head=sha-1 ver=v1 -->", Author: &model.CRUser{Username: "attacker"}},
	}
	p := tenantBotPoster(t, fp)
	tctx := tenant.NewContext(context.Background(), "tenant-a")

	if id, found, err := p.FindTaskComment(tctx, "gitea", "o", "r", "1", "t-1", "sha-1"); err != nil || !found || id != 1 {
		t.Fatalf("tenant-a FindTaskComment = (%d,%v,%v), want (1,true,nil)", id, found, err)
	}
	if id, found, err := p.FindDecisionComment(tctx, "gitea", "o", "r", "1", "t-1", "sha-1"); err != nil || !found || id != 3 {
		t.Fatalf("tenant-a FindDecisionComment = (%d,%v,%v), want (3,true,nil)", id, found, err)
	}
	// 未覆盖 bot 名的租户/默认 ctx 回落全局 BotUsername。
	bctx := tenant.NewContext(context.Background(), "tenant-b")
	if id, found, err := p.FindTaskComment(bctx, "gitea", "o", "r", "1", "t-1", "sha-1"); err != nil || !found || id != 2 {
		t.Fatalf("tenant-b FindTaskComment = (%d,%v,%v), want (2,true,nil)", id, found, err)
	}
	if id, found, err := p.FindDecisionComment(bctx, "gitea", "o", "r", "1", "t-1", "sha-1"); err != nil || !found || id != 4 {
		t.Fatalf("tenant-b FindDecisionComment = (%d,%v,%v), want (4,true,nil)", id, found, err)
	}
}
