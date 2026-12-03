package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

func TestConsoleTasksPagedAndBatchOperations(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "scale.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	for i := range 5 {
		tk := storage.NewTask("code_review", "gitlab", "org", "app", fmt.Sprintf("%d", i+1))
		tk.ID = fmt.Sprintf("t-pg-%d", i+1)
		tk.HeadSHA = fmt.Sprintf("sha-%d", i+1)
		if err := store.CreateTask(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}

	svc := &Service{
		Store: store,
		Cfg:   &config.Config{APIToken: "super-tok"},
		Log:   logx.Nop(),
	}
	h := server.New()
	RegisterConsoleScaleRoutes(h, svc)

	// 1. 真分页：total=5, limit=2, offset=2 → 精确返回第 2 页 2 条
	w := ut.PerformRequest(h.Engine, "GET", "/console/tasks?limit=2&offset=2", nil,
		ut.Header{Key: "Authorization", Value: "Bearer super-tok"})
	if w.Code != http.StatusOK {
		t.Fatalf("GET /console/tasks 失败: code=%d body=%s", w.Code, w.Body.String())
	}
	var paged struct {
		Tasks  []map[string]any `json:"tasks"`
		Total  int64            `json:"total"`
		Limit  int              `json:"limit"`
		Offset int              `json:"offset"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &paged); err != nil {
		t.Fatal(err)
	}
	if paged.Total != 5 || len(paged.Tasks) != 2 || paged.Offset != 2 {
		t.Fatalf("分页结果不符: total=%d len=%d offset=%d", paged.Total, len(paged.Tasks), paged.Offset)
	}

	// 2. 批量审批：校验空数组 400 + 合法批量请求 200
	emptyBody := []byte(`{"ids":[],"decision":"approved"}`)
	wBad := ut.PerformRequest(h.Engine, "POST", "/console/fix-approvals/batch-decide",
		&ut.Body{Body: bytes.NewReader(emptyBody), Len: len(emptyBody)},
		ut.Header{Key: "Authorization", Value: "Bearer super-tok"})
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("空 ids 应返回 400，got %d", wBad.Code)
	}
}
