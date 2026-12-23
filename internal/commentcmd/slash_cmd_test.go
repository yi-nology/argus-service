package commentcmd

import "testing"

func TestExtractQuestionSupportsSlashCommand(t *testing.T) {
	if got := ExtractQuestion("/argus review --template analyst", "argus-bot"); got != "review --template analyst" {
		t.Fatalf("斜杠命令解析不符: got %q", got)
	}
	if got := ExtractQuestion("> /argus review\n普通讨论", "argus-bot"); got != "" {
		t.Fatalf("引用行内的 /argus 不应误触发: got %q", got)
	}
	if got := ExtractQuestion("请 @argus-bot /argus review 看登录模块", "argus-bot"); got != "review 看登录模块" {
		t.Fatalf("mention 后混写 /argus 前缀应归一: got %q", got)
	}
	if fp, ok := ExtractSuppressFP("SUPPRESS fp:abcdef12"); !ok || fp != "abcdef12" {
		t.Fatalf("大写 SUPPRESS 应正确解析: fp=%q ok=%v", fp, ok)
	}
	if _, ok := ExtractSuppressFP("suppressor fp:abcdef12"); ok {
		t.Fatal("suppressor 不得误命中 suppress 词边界")
	}
}
