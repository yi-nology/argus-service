// service_webhook_replay_test.go —— D4 完整重放：留痕行（载荷 + 头）→ 重建
// 框架无关输入 → 与 live 同一条 processWebhook（签名复验 / 解析 / 派发）。
package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// giteaPROpenedFixture SDK gitea 夹具同款最小 PR opened 载荷（testdata/
// webhooks/pull_request_opened.json 的 body 段）。
const giteaPROpenedFixture = `{
  "action": "opened",
  "number": 7,
  "pull_request": {
    "number": 7,
    "title": "t",
    "body": "d",
    "state": "open",
    "head": {"ref": "f", "sha": "abc123"},
    "base": {"ref": "main", "sha": "def456"},
    "draft": false,
    "merged": false,
    "html_url": "https://example.com/owner/repo/pulls/7",
    "user": {"id": 1, "login": "dev"},
    "created_at": "2024-01-01T00:00:00Z",
    "updated_at": "2024-01-01T00:00:00Z",
    "id": 98123
  },
  "repository": {"id": 99, "full_name": "owner/repo"},
  "sender": {"id": 1, "login": "dev"}
}`

// signGitea 现算 X-Gitea-Signature（HMAC-SHA256，sha256=hex——SDK 注册表
// 同款格式）：body 未变 ⇒ 留痕头重放时签名原样复验通过。
func signGitea(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// replayService 组装带真 SDK 的 Service（真 gitea provider ⇒ 真签名验证 + 真解析）。
func replayService(t *testing.T, store *storage.Store, secret string) *Service {
	t.Helper()
	cfg := &config.Config{Platforms: map[string]config.PlatformConfig{
		"gitea": {Token: "tk", Secret: secret},
	}}
	sdk, err := argusctx.NewSDKCtx(cfg, logx.Nop())
	if err != nil {
		t.Fatalf("NewSDKCtx: %v", err)
	}
	return &Service{Cfg: cfg, SDK: sdk, Store: store, Log: testLogger{}}
}

// TestInboundHeadersCodec 留痕头编解码：重放所需头（delivery/事件/签名）保留，
// 凭证类头（Authorization/Cookie）剔除——留痕是排查面不是凭证库。
func TestInboundHeadersCodec(t *testing.T) {
	h := http.Header{}
	h.Set("X-Gitea-Delivery", "d-1")
	h.Set("X-Gitea-Event", "pull_request")
	h.Set("X-Gitea-Signature", "sha256=abc")
	h.Set("Authorization", "Bearer super-secret")
	h.Set("Cookie", "session=xyz")
	js := encodeInboundHeaders(h)
	if strings.Contains(js, "super-secret") || strings.Contains(js, "session=xyz") {
		t.Fatalf("凭证类头不应落库: %s", js)
	}
	if !strings.Contains(js, "d-1") || !strings.Contains(js, "sha256=abc") {
		t.Fatalf("重放所需头应保留: %s", js)
	}
	got := decodeInboundHeaders(js)
	if got.Get("X-Gitea-Delivery") != "d-1" || got.Get("X-Gitea-Signature") != "sha256=abc" {
		t.Fatalf("解码丢头: %v", got)
	}
	if got.Get("Authorization") != "" {
		t.Fatal("凭证类头解码后不应存在")
	}
}

// TestReplayInboundPayload_FullReplay 完整重放：留痕行 → 重建输入 → 签名
// 复验通过 → 事件解析 → 派发建任务（与 live 同一 processWebhook 入口）。
func TestReplayInboundPayload_FullReplay(t *testing.T) {
	const secret = "whsec-replay"
	store, err := storage.Open(filepath.Join(t.TempDir(), "replay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := replayService(t, store, secret)

	body := giteaPROpenedFixture
	headers := http.Header{}
	headers.Set("X-Gitea-Event", "pull_request")
	headers.Set("X-Gitea-Delivery", "delivery-replay-1")
	headers.Set("X-Gitea-Signature", signGitea(secret, body))

	// 模拟 live 留痕（recordInbound 同款落库）。
	ctx := context.Background()
	row := &storage.WebhookInboundPayload{
		ID:          "whi-replay-1",
		Platform:    "gitea",
		EventID:     "delivery-replay-1",
		EventType:   "pull_request",
		Payload:     body,
		HeadersJSON: encodeInboundHeaders(headers),
		SignatureOK: true,
		Outcome:     "accepted",
		ReceivedAt:  time.Now(),
	}
	if err := store.InsertWebhookInboundPayload(ctx, row); err != nil {
		t.Fatalf("insert: %v", err)
	}

	taskID, dup, err := svc.ReplayInboundPayload(ctx, "whi-replay-1")
	if err != nil {
		t.Fatalf("ReplayInboundPayload: %v", err)
	}
	if dup {
		t.Fatal("首次重放不应 duplicate")
	}
	if taskID == "" {
		t.Fatal("完整重放应派生任务（解析 + 派发走通）")
	}
	// 派生任务落库且挂 EventID（幂等键）。
	got, err := store.GetTask(ctx, taskID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.EventID == nil || *got.EventID != "delivery-replay-1" {
		t.Fatalf("任务 EventID 不符: %v", got.EventID)
	}

	// 血缘：重放留痕行指向原行。
	rows, err := store.ListWebhookInboundPayloads(ctx, "gitea", time.Now().Add(-time.Hour), 50)
	if err != nil {
		t.Fatal(err)
	}
	var lineage bool
	for _, r := range rows {
		if r.ReplayOf == "whi-replay-1" && r.Outcome == "replayed:accepted" {
			lineage = true
		}
	}
	if !lineage {
		t.Fatalf("应有重放血缘行（replay_of=whi-replay-1）: %+v", rows)
	}

	// 二次重放：EventID 幂等拦下（duplicate=true，不建新任务）。
	taskID2, dup2, err := svc.ReplayInboundPayload(ctx, "whi-replay-1")
	if err != nil {
		t.Fatalf("二次重放: %v", err)
	}
	if !dup2 {
		t.Fatal("已派生任务的载荷重放应 duplicate")
	}
	if taskID2 != taskID {
		t.Fatalf("duplicate 应回既有任务: %s vs %s", taskID2, taskID)
	}
}

// TestReplayInboundPayload_StubShortCircuit 已派生任务的载荷：直接短路回
// 既有任务（不再走处理入口——幂等语义在重放面同样成立）。
func TestReplayInboundPayload_StubShortCircuit(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "replay-dup.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := replayService(t, store, "s")
	ctx := context.Background()
	if err := store.InsertWebhookInboundPayload(ctx, &storage.WebhookInboundPayload{
		ID: "whi-dup", Platform: "gitea", Payload: "{}", TaskID: "t-existing",
		Outcome: "accepted", ReceivedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	taskID, dup, err := svc.ReplayInboundPayload(ctx, "whi-dup")
	if err != nil || !dup || taskID != "t-existing" {
		t.Fatalf("got task=%q dup=%v err=%v", taskID, dup, err)
	}
}
