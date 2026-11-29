package commentcmd

import (
	"encoding/json"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/runtime"
)

// TestGitLabNoteCommentRouting 钉评论事件的路由与解析词表：canonical
// comment.created（SDK v0.72+ 七后端统一）与旧词表 issue_comment/cr.note 都必须
// 进评论链路。词表漏配曾让 GitLab 评论命令（@触发词 ask/describe/suppress/fix）
// 整条链路静默落白名单 skip——webhook 到得了、命令永远不处理，且无任何 ERROR
// （v3.114.0 实测修复 GitLab；v3.115.0 扩全平台 canonical，此测试防复发）。
func TestGitLabNoteCommentRouting(t *testing.T) {
	note := func(body string, system bool, iid int) string {
		b, _ := json.Marshal(map[string]any{
			"object_attributes": map[string]any{"note": body, "system": system},
			"merge_request":     map[string]any{"iid": iid},
		})
		return string(b)
	}
	canonical := runtime.EventTypeComment + runtime.CommentActionCreated

	// canonical（v3.115.0 全平台主路径）：SDK 归一化结构直取，不重解 RawPayload。
	ev := &model.NormalizedEvent{
		Type:       canonical,
		Comment:    &model.IssueComment{Body: "@argus 为什么是 high"},
		CR:         &model.ChangeRequest{Number: "165"},
		RawPayload: json.RawMessage(note("@argus 为什么是 high", false, 165)),
	}
	if !IsCommentEvent(ev) {
		t.Fatal("canonical comment.created 应识别为评论事件（修复前整条 GitLab 评论链路死于此）")
	}
	meta, ok := ParseCommentMeta(ev)
	if !ok || meta.PRNumber != 165 || meta.Body != "@argus 为什么是 high" {
		t.Fatalf("canonical 结构解析失真: ok=%v meta=%+v", ok, meta)
	}

	// canonical 排除态：普通 issue/commit 评论（无 CR）、非法号。
	if _, ok := ParseCommentMeta(&model.NormalizedEvent{
		Type: canonical, Comment: &model.IssueComment{Body: "x"}}); ok {
		t.Fatal("无 CR（普通 issue 评论）不应解析为命令评论")
	}
	if _, ok := ParseCommentMeta(&model.NormalizedEvent{
		Type: canonical, Comment: &model.IssueComment{Body: "x"},
		CR: &model.ChangeRequest{Number: "abc"}}); ok {
		t.Fatal("非数字 CR 号不应解析为命令评论")
	}

	// 旧词表兼容：cr.note 走 GitLab RawPayload 形状。
	evOld := &model.NormalizedEvent{Type: "cr.note", RawPayload: json.RawMessage(note("旧词表", false, 7))}
	if !IsCommentEvent(evOld) {
		t.Fatal("旧词表 cr.note 应保持兼容")
	}
	if m, ok := ParseCommentMeta(evOld); !ok || m.PRNumber != 7 {
		t.Fatalf("旧词表形状应可解析: ok=%v m=%+v", ok, m)
	}

	// 排除态：system note 与非 MR 评论（iid=0）。
	evSys := &model.NormalizedEvent{Type: "cr.note", RawPayload: json.RawMessage(note("closed", true, 165))}
	if _, ok := ParseCommentMeta(evSys); ok {
		t.Fatal("system note 不应解析为命令评论")
	}
	evIssue := &model.NormalizedEvent{Type: "cr.note", RawPayload: json.RawMessage(note("x", false, 0))}
	if _, ok := ParseCommentMeta(evIssue); ok {
		t.Fatal("iid=0（非 MR 评论）不应解析为命令评论")
	}
}

// TestNormalizeCommentEventGitHubIssueComment 回归钉（实测 bug）：SDK 的 GitHub
// IssueCommentEvent 分支不填 Comment——NormalizeCommentEvent 须以负载兜底
// Comment/CR，否则 ParseCommentMeta 静默早退，@bot 评论指令链全死（webhook
// 实测三连静默吞）。
func TestNormalizeCommentEventGitHubIssueComment(t *testing.T) {
	raw := []byte(`{"action":"created","issue":{"number":7,"pull_request":{"url":"https://api.github.com/x"}},
		"comment":{"id":42,"body":"@argus-bot ask 影响性能吗"},
		"repository":{"full_name":"acme/app","name":"app","owner":{"login":"acme"}},
		"sender":{"login":"tester"}}`)
	ev := &model.NormalizedEvent{Type: runtime.EventTypeComment + runtime.CommentActionCreated, RawPayload: raw}
	NormalizeCommentEvent(ev)

	meta, ok := ParseCommentMeta(ev)
	if !ok {
		t.Fatal("归一后 ParseCommentMeta 应成功（此前 Comment 全链无人填 → 静默早退）")
	}
	if meta.Body != "@argus-bot ask 影响性能吗" || meta.PRNumber != 7 || meta.CommentID != 42 {
		t.Fatalf("meta 解析不对: %+v", meta)
	}

	// 普通 issue 评论（无 pull_request）不算 PR 评论，CR 不兜底。
	ev2 := &model.NormalizedEvent{Type: runtime.EventTypeComment + runtime.CommentActionCreated,
		RawPayload: []byte(`{"action":"created","issue":{"number":8},"comment":{"id":1,"body":"hi"},"repository":{"full_name":"a/b"}}`)}
	NormalizeCommentEvent(ev2)
	if _, ok := ParseCommentMeta(ev2); ok {
		t.Fatal("普通 issue 评论不应过 PR 判定")
	}
}
