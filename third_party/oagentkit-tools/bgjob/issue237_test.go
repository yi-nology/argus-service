package bgjob

// 2026-12-11 巡检回归（tools#237）：三类确定性启动错误补哨兵——调用方按错误
// 种类分支（errors.Is），不再解析中文文案（文案即协议，一改即静默失效）。

import (
	"context"
	"testing"

	"github.com/oekit/pkg/errors"
)

// TestStartErrorSentinels 三类启动错误的哨兵可判定，且错误文本逐字不变。
func TestStartErrorSentinels(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want error
		text string
	}{
		{
			name: "nil 会话",
			err:  startErr(t, nil, "echo hi", WithOutputPath("/tmp/o.log")),
			want: ErrNilSession,
			text: "bgjob: Session 为 nil",
		},
		{
			name: "空命令",
			err:  startErr(t, localSession{}, "  ", WithOutputPath("/tmp/o.log")),
			want: ErrEmptyCmd,
			text: "bgjob: 命令为空",
		},
		{
			name: "缺输出路径",
			err:  startErr(t, localSession{}, "echo hi"),
			want: ErrMissingOutputPath,
			text: "bgjob: 缺少 WithOutputPath（输出重定向由调用方给，见 WithOutputPath）",
		},
	}
	for _, c := range cases {
		if !errors.Is(c.err, c.want) {
			t.Errorf("%s：errors.Is 应成立: %v", c.name, c.err)
		}
		// 文本逐字不变——文案是既有消费面的约定，不能因补哨兵而改动。
		if c.err.Error() != c.text {
			t.Errorf("%s：错误文本应逐字不变\n got: %s\nwant: %s",
				c.name, c.err.Error(), c.text)
		}
	}
}

// startErr 调 Start 取错误（无错即测试失败）。
func startErr(t *testing.T, sess Session, cmd string, opts ...StartOption) error {
	t.Helper()
	_, err := Start(context.Background(), sess, cmd, opts...)
	if err == nil {
		t.Fatal("期望报错，实际无错")
	}
	return err
}
