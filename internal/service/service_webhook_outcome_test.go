// service_webhook_outcome_test.go —— 入站留痕 outcome 账本回归：
// admission 预写 accepted 行之后被白名单/重复投递拦下的路径必须回填真实
// outcome，不能留下“accepted 但无 task_id”的假账。
package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

func signedGiteaInbound(t *testing.T, secret, delivery, body string) *webhookInbound {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	headers := http.Header{}
	headers.Set("X-Gitea-Event", "pull_request")
	headers.Set("X-Gitea-Delivery", delivery)
	headers.Set("X-Gitea-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	return &webhookInbound{
		Method: "POST", Path: "/webhook/gitea", Body: []byte(body),
		Headers: headers, Remote: "127.0.0.1:1234",
	}
}

func outcomeRows(t *testing.T, st *storage.Store, delivery string) []storage.WebhookInboundPayload {
	t.Helper()
	rows, err := st.ListWebhookInboundPayloads(context.Background(), "gitea", time.Time{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	var out []storage.WebhookInboundPayload
	for _, r := range rows {
		if r.EventID == delivery {
			out = append(out, r)
		}
	}
	return out
}

func TestWebhookInboundOutcomeAllowlistSkipped(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "outcome-skip.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const secret = "whsec-outcome"
	cfg := &config.Config{
		Platforms:     map[string]config.PlatformConfig{"gitea": {Token: "tk", Secret: secret}},
		RepoAllowlist: []string{"gitea:someone/else"},
	}
	sdk, err := argusctx.NewSDKCtx(cfg, logx.Nop())
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{Cfg: cfg, SDK: sdk, Store: st, Log: testLogger{}}
	in := signedGiteaInbound(t, secret, "delivery-skip", giteaPROpenedFixture)
	resp, code := svc.processWebhook(context.Background(), in, "gitea")
	if code != http.StatusOK || resp == nil || resp.Status != whSkipped {
		t.Fatalf("白名单外应 skipped: code=%d resp=%+v", code, resp)
	}
	rows := outcomeRows(t, st, "delivery-skip")
	if len(rows) != 1 || rows[0].Outcome != storage.WebhookOutcomeSkipped {
		t.Fatalf("留痕应单行 skipped: %+v", rows)
	}
}

func TestWebhookInboundOutcomeDuplicateUpdated(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "outcome-dup.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const secret = "whsec-outcome-dup"
	cfg := &config.Config{
		Platforms: map[string]config.PlatformConfig{"gitea": {Token: "tk", Secret: secret}},
	}
	sdk, err := argusctx.NewSDKCtx(cfg, logx.Nop())
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{Cfg: cfg, SDK: sdk, Store: st, Log: testLogger{}}
	body := giteaPROpenedFixture
	in1 := signedGiteaInbound(t, secret, "delivery-dup", body)
	resp, code := svc.processWebhook(context.Background(), in1, "gitea")
	if code != http.StatusOK || resp == nil || resp.Status != whAccepted {
		t.Fatalf("首次投递应建任务: code=%d resp=%+v", code, resp)
	}
	in2 := signedGiteaInbound(t, secret, "delivery-dup", body)
	resp2, code := svc.processWebhook(context.Background(), in2, "gitea")
	if code != http.StatusOK || resp2 == nil || resp2.Status != "duplicate" {
		t.Fatalf("重复投递应 duplicate: code=%d resp=%+v", code, resp2)
	}
	rows := outcomeRows(t, st, "delivery-dup")
	if len(rows) != 2 {
		t.Fatalf("两次投递应两行留痕: %+v", rows)
	}
	// 两次投递一行 task_created（首建）/一行 duplicate（重投），均须带 task_id；
	// 不得残留 admission 预写的 accepted 空账。
	var created, dup bool
	for _, r := range rows {
		if r.Outcome == storage.WebhookOutcomeAccepted && r.TaskID == "" {
			t.Fatalf("不应残留 accepted 但无 task_id 的假账: %+v", rows)
		}
		if r.Outcome == "task_created" && r.TaskID != "" {
			created = true
		}
		if r.Outcome == "duplicate" && r.TaskID != "" {
			dup = true
		}
	}
	if !created || !dup {
		t.Fatalf("留痕应含 task_created+duplicate 且带 task_id: %+v", rows)
	}
}
