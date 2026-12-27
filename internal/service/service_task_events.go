// service_task_events.go —— V14-d 持久化执行事件补读（#348）服务面。
//
// 读面语义与 harness Watch 游标一致：after = 最后消费的 seq（0 = 从头），返回
// seq > after 的升序事件；游标落在已裁剪区间时首条为 truncated 哨兵
// （seq=droppedBefore，payload={"dropped":N}），不静默跳号；nextAfter 为本次
// 返回的最大 seq（无新事件时为原 after）。
//
// 鉴权与租户约束沿用任务读面：GetTask（租户谓词）+ taskVisible（token 仓库
// 约束）；不可见按不存在处理（404，不泄露存在性，同 TaskStages 纪律）。
package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/storage"
)

// ListTaskEvents 按游标补读持久化执行事件（#348）：400 非法参数 / 404 任务
// 不存在或不可见 / 500 存储失败。
func (s *Service) ListTaskEvents(ctx context.Context, taskID string, after int64) (*argus.TaskEventsResponse, int) {
	return listTaskEvents(s, ctx, taskID, after)
}

// listTaskEvents 的包级实现（转发壳见 ListTaskEvents）。
func listTaskEvents(s *Service, ctx context.Context, taskID string, after int64) (*argus.TaskEventsResponse, int) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" || after < 0 {
		return nil, http.StatusBadRequest
	}
	t, err := s.Store.GetTask(ctx, taskID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return nil, http.StatusNotFound
		}
		return nil, http.StatusInternalServerError
	}
	if !taskVisible(s, ctx, t.Platform, t.Owner, t.Repo) {
		// 域外按不存在处理（不泄露存在性），与 GetTask/TaskStages 同纪律。
		return nil, http.StatusNotFound
	}
	rows, droppedBefore, err := s.Store.ExecEventsAfter(ctx, taskID, after, storage.DefaultExecEventsRetention)
	if err != nil {
		s.log().Error("argus.task.events_read_failed", "task_id", taskID, "error", err.Error())
		return nil, http.StatusInternalServerError
	}
	events := make([]*argus.TaskEvent, 0, len(rows)+1)
	last := after
	truncated := false
	if droppedBefore > 0 && after < droppedBefore {
		truncated = true
		at := time.Now().UnixMilli()
		payload := fmt.Sprintf(`{"dropped":%d}`, droppedBefore-after)
		events = append(events, &argus.TaskEvent{
			Seq: droppedBefore, Type: "truncated", At: &at, Payload: &payload,
		})
		last = droppedBefore
	}
	for _, r := range rows {
		at := r.CreatedAt.UnixMilli()
		ev := &argus.TaskEvent{Seq: r.Seq, Type: r.Type, At: &at}
		if len(r.Payload) > 0 {
			p := string(r.Payload)
			ev.Payload = &p
		}
		events = append(events, ev)
		if r.Seq > last {
			last = r.Seq
		}
	}
	return &argus.TaskEventsResponse{
		Events:    events,
		Truncated: &truncated,
		NextAfter: &last,
	}, http.StatusOK
}
