package ptc_test

import (
	"context"
	"testing"

	"github.com/oekit/pkg/errors"

	"github.com/oagentkit/tools/ptc"
)

// TestCompileSyntaxErrorCarriesLocation 语法错误在 Compile 即报（kernel#553）：
// *SyntaxError 带定位，且 Error() 文案与 Run 的 syntax kind 结果逐字同形——
// 按文案展示的消费方零感知，按结构取定位的消费方拿到 Location。
func TestCompileSyntaxErrorCarriesLocation(t *testing.T) {
	_, err := ptc.Compile("return (")
	if err == nil {
		t.Fatal("语法错误程序编译应报错")
	}
	var se *ptc.SyntaxError
	if !errors.As(err, &se) {
		t.Fatalf("错误应是 *SyntaxError，实得 %T", err)
	}
	if !se.Location.Valid() {
		t.Fatalf("SyntaxError 应带定位，实得 %+v", se.Location)
	}
	res := ptc.Run(context.Background(), "return (", nil, ptc.Options{})
	if res.ErrorKind != ptc.ErrorKindSyntax {
		t.Fatalf("Run 的语法错误 kind 应为 %s，实得 %s", ptc.ErrorKindSyntax, res.ErrorKind)
	}
	if res.Error != se.Error() {
		t.Fatalf("文案应与 Run 逐字同形：\n Compile %q\n Run     %q", se.Error(), res.Error)
	}
}

// TestRunCompiledMatchesRun 句柄路径与源码路径同果（kernel#553）：同一程序
// 两种入口的 OK/Value/CallLog 语义一致——句柄只免编译，不改执行面。
func TestRunCompiledMatchesRun(t *testing.T) {
	ctx := context.Background()
	src := "return 42"
	p, err := ptc.Compile(src)
	if err != nil {
		t.Fatalf("编译失败: %v", err)
	}
	r1 := ptc.Run(ctx, src, nil, ptc.Options{})
	r2 := ptc.RunCompiled(ctx, p, nil, ptc.Options{})
	if !r1.OK || !r2.OK {
		t.Fatalf("两入口都应成功：%+v / %+v", r1, r2)
	}
	if r1.Value != r2.Value {
		t.Fatalf("Value 不一致：%q vs %q", r1.Value, r2.Value)
	}
	if len(r1.CallLog) != len(r2.CallLog) {
		t.Fatalf("CallLog 语义应一致：%d vs %d", len(r1.CallLog), len(r2.CallLog))
	}
	// 句柄可重跑：同一句柄第二次执行同果（编译一次、执行多次的「多次」侧）
	r3 := ptc.RunCompiled(ctx, p, nil, ptc.Options{})
	if !r3.OK || r3.Value != r1.Value {
		t.Fatalf("句柄重跑应同果，实得 %+v", r3)
	}
}

// TestRunCompiledNilHandleDefensive 零值句柄按坏输入收敛为 Result（kernel#553）：
// 「恒返回 Result 不 panic」的承诺对句柄入口同样兑现。
func TestRunCompiledNilHandleDefensive(t *testing.T) {
	res := ptc.RunCompiled(context.Background(), ptc.Program{}, nil, ptc.Options{})
	if res.OK || res.Error == "" {
		t.Fatalf("空句柄应报错返回，实得 %+v", res)
	}
	res2 := ptc.RunCompiled(context.Background(), ptc.Program{}, nil, ptc.Options{})
	if res2.OK || res2.Error == "" {
		t.Fatalf("零值句柄应报错返回，实得 %+v", res2)
	}
}
