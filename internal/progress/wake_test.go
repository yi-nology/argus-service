// wake_test.go —— R5 扇出唤醒信号：非阻塞、合并突发（信号丢失等价于等
// fanout ticker，不丢事件）+ NewEventID 唯一性与失败退化路径。
package progress

import (
	"errors"
	"regexp"
	"testing"
)

func TestSignalWakeCoalesces(t *testing.T) {
	// 排空可能残留的信号（同包并行测试/上一次用例）。
	for {
		select {
		case <-Wake:
			continue
		default:
		}
		break
	}
	SignalWake()
	SignalWake() // 缓冲 1：第二次合并丢弃
	select {
	case <-Wake:
	default:
		t.Fatal("SignalWake 后应有一个唤醒信号")
	}
	select {
	case <-Wake:
		t.Fatal("突发应合并为单个唤醒信号")
	default:
	}
}

// TestNewEventID 唯一性 + uuid 失败退化（P1-05 契约：退化不阻塞事件面）。
// 失败注入走 bus.go 的 uuidFn 测试缝（crypto/rand 失败单测不可注入）。
func TestNewEventID(t *testing.T) {
	if NewEventID() == "" {
		t.Fatal("事件 ID 不应为空")
	}
	if a, b := NewEventID(), NewEventID(); a == b {
		t.Fatal("连续两次取事件 ID 不应相同")
	}

	orig := uuidFn
	uuidFn = func() (string, error) { return "", errors.New("crypto/rand unavailable") }
	t.Cleanup(func() { uuidFn = orig })

	id := NewEventID()
	if !regexp.MustCompile(`^ev-\d+$`).MatchString(id) {
		t.Fatalf("uuid 失败应退化为 ev-<纳秒>，got %q", id)
	}
}
