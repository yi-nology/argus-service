// task_events_http_test.go —— GET /tasks/:taskId/events（#348 V14-d）HTTP 契约：
// 游标补读 200、after 非法 400、跨仓 404 不泄露存在性、租户隔离 404。
package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

type taskEventsEnv struct {
	Data struct {
		Events []struct {
			Seq     int64   `json:"seq"`
			Type    string  `json:"type"`
			Payload *string `json:"payload"`
		} `json:"events"`
		Truncated *bool  `json:"truncated"`
		NextAfter *int64 `json:"nextAfter"`
	} `json:"data"`
}

func decodeTaskEvents(t *testing.T, body string) taskEventsEnv {
	t.Helper()
	var env taskEventsEnv
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("响应解析失败: %v\n%s", err, body)
	}
	return env
}

func TestTaskEventsHTTP(t *testing.T) {
	s := newStack(t, stackOpts{apiTokens: "tok-r:read@gitea:myorg/*,tok-all:read"})
	mine := seedDoneTask(t, s, "gitea", "myorg", "app", "aaaaaaaaaaaaaaaaaaaa")
	ctx := context.Background()
	now := time.Now()
	for i, typ := range []string{"started", "output", "finished"} {
		if _, err := s.store.AppendExecEvent(ctx, mine.ID, typ, []byte("p"+typ), now.Add(time.Duration(i)*time.Millisecond)); err != nil {
			t.Fatalf("append %s: %v", typ, err)
		}
	}

	// 从头补读：3 条升序，nextAfter=3，未截断。
	code, body := authzDo(t, s, http.MethodGet, "/tasks/"+mine.ID+"/events", "tok-r", "")
	if code != http.StatusOK {
		t.Fatalf("事件补读 = %d body=%s", code, body)
	}
	env := decodeTaskEvents(t, body)
	if len(env.Data.Events) != 3 || env.Data.Events[0].Seq != 1 || env.Data.Events[2].Seq != 3 {
		t.Fatalf("事件序列失真: %+v", env.Data.Events)
	}
	if env.Data.Events[0].Type != "started" || env.Data.Events[1].Payload == nil || *env.Data.Events[1].Payload != "poutput" {
		t.Fatalf("事件内容失真: %+v", env.Data.Events)
	}
	if env.Data.Truncated == nil || *env.Data.Truncated || env.Data.NextAfter == nil || *env.Data.NextAfter != 3 {
		t.Fatalf("游标字段失真: truncated=%v next=%v", env.Data.Truncated, env.Data.NextAfter)
	}

	// 断连后 from after=2：只拿到 seq3。
	code, body = authzDo(t, s, http.MethodGet, "/tasks/"+mine.ID+"/events?after=2", "tok-r", "")
	if code != http.StatusOK {
		t.Fatalf("游标补读 = %d body=%s", code, body)
	}
	env = decodeTaskEvents(t, body)
	if len(env.Data.Events) != 1 || env.Data.Events[0].Seq != 3 {
		t.Fatalf("游标补读失真: %+v", env.Data.Events)
	}

	// 非法 after → 400。
	if code, _ := authzDo(t, s, http.MethodGet, "/tasks/"+mine.ID+"/events?after=abc", "tok-all", ""); code != http.StatusBadRequest {
		t.Fatalf("非法 after = %d（期望 400）", code)
	}
	if code, _ := authzDo(t, s, http.MethodGet, "/tasks/"+mine.ID+"/events?after=-1", "tok-all", ""); code != http.StatusBadRequest {
		t.Fatalf("负 after = %d（期望 400）", code)
	}

	// 跨仓：按不存在处理（404 不泄露存在性）。
	theirs := seedDoneTask(t, s, "gitea", "other", "secret", "bbbbbbbbbbbbbbbbbbbb")
	if code, _ := authzDo(t, s, http.MethodGet, "/tasks/"+theirs.ID+"/events", "tok-r", ""); code != http.StatusNotFound {
		t.Fatalf("跨仓事件补读 = %d（期望 404）", code)
	}

	// 租户隔离：非 default 租户任务对 default token 不可见（404）；本租户可读。
	txCtx := tenant.NewContext(ctx, "tenant-web")
	taskX := storage.NewTask("code_review", "gitea", "myorg", "app", "77")
	taskX.TenantID = "tenant-web"
	taskX.Status = storage.StatusDone
	if err := s.store.CreateTask(txCtx, taskX); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.AppendExecEvent(txCtx, taskX.ID, "started", nil, now); err != nil {
		t.Fatal(err)
	}
	if code, _ := authzDo(t, s, http.MethodGet, "/tasks/"+taskX.ID+"/events", "tok-all", ""); code != http.StatusNotFound {
		t.Fatalf("跨租户事件补读 = %d（期望 404）", code)
	}
	// tok-r 属于 default 租户，非 default 任务的读面同样不可见。
	if code, _ := authzDo(t, s, http.MethodGet, "/tasks/"+taskX.ID+"/events", "tok-r", ""); code != http.StatusNotFound {
		t.Fatalf("default token 读非 default 租户任务 = %d（期望 404）", code)
	}
}
