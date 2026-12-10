// wake_test.go —— R5 扇出唤醒信号：非阻塞、合并突发（信号丢失等价于等
// fanout ticker，不丢事件）。
package progress

import "testing"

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