// harness_event_sink.go —— V14-d 执行事件持久化接线（#348）。
//
// harness publish 时 best-effort 同步追加进 exec_events；失败只告警不阻断执行
// （进程内环仍是 Watch 实时权威，持久化只是断连/换副本/重启后的补读来源）。
package bootstrap

import (
	"context"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/harness"
	"github.com/yi-nology/argus/internal/storage"
)

// harnessEventSink harness.EventSink 的存储实现。
type harnessEventSink struct {
	store *storage.Store
	log   logx.Logger
}

// newHarnessEventSink 按 store 装配 sink（nil store 返回 nil = 不持久化）。
func newHarnessEventSink(store *storage.Store, log logx.Logger) harness.EventSink {
	if store == nil {
		return nil
	}
	return &harnessEventSink{store: store, log: log}
}

// AppendExecEvent 追加事件；失败告警（不向上阻断——harness 侧也忽略返回错误）。
func (s *harnessEventSink) AppendExecEvent(ctx context.Context, taskID, typ string, payload []byte, at time.Time) error {
	if _, err := s.store.AppendExecEvent(ctx, taskID, typ, payload, at); err != nil {
		if s.log != nil {
			s.log.Warn("argus.harness.exec_event_append_failed",
				"task", taskID, "type", typ, "error", err.Error())
		}
		return err
	}
	return nil
}
