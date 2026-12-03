package service

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/oekit/logx"
	gpmodel "github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/commentcmd"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

type commentGateProvider struct {
	provider.Provider
	provider.IssueManager
	provider.CollaboratorManager

	mu      sync.Mutex
	replies []string
	collabs []*gpmodel.Collaborator
}

func (p *commentGateProvider) Platform() gpmodel.Platform { return "gitea" }
func (p *commentGateProvider) Capabilities() provider.CapabilitySet {
	return provider.CapabilitySet{Issues: true}
}
func (p *commentGateProvider) CreateIssueComment(_ context.Context, _, _, _, body string) (*gpmodel.IssueComment, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.replies = append(p.replies, body)
	return &gpmodel.IssueComment{ID: int64(len(p.replies)), Body: body}, nil
}
func (p *commentGateProvider) CreateNote(_ context.Context, _, _, _, body string) (string, error) {
	c, err := p.CreateIssueComment(context.Background(), "", "", "", body)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(rune('0' + c.ID))), nil
}
func (p *commentGateProvider) ListCollaborators(context.Context, string, string) ([]*gpmodel.Collaborator, error) {
	return p.collabs, nil
}
func (p *commentGateProvider) GetCR(context.Context, string, string, string) (*gpmodel.ChangeRequest, error) {
	return &gpmodel.ChangeRequest{Number: "1", Title: "test pr", HeadSHA: "sha1"}, nil
}
func (p *commentGateProvider) GetCRDiff(context.Context, string, string, string) (*gpmodel.MergeDiff, error) {
	return &gpmodel.MergeDiff{RawDiff: "+line1"}, nil
}
func (p *commentGateProvider) lastReply() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.replies) == 0 {
		return ""
	}
	return p.replies[len(p.replies)-1]
}

type failingChatModel struct{ err error }

func (m failingChatModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return nil, m.err
}
func (m failingChatModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, m.err
}
func (m failingChatModel) BindTools([]*schema.ToolInfo) error { return nil }

var _ model.BaseChatModel = failingChatModel{}

func makePRCommentEvent(actor, body string) *gpmodel.NormalizedEvent {
	raw, _ := json.Marshal(map[string]any{
		"comment": map[string]any{"id": 10, "body": body},
		"issue":   map[string]any{"number": 1, "pull_request": map[string]any{"url": "https://example.com/pr/1"}},
	})
	return &gpmodel.NormalizedEvent{
		Type:       "issue_comment",
		Source:     gpmodel.Platform("gitea"),
		Actor:      &gpmodel.CRUser{Username: actor},
		Repo:       &gpmodel.EventRepo{Owner: "acme", Name: "app"},
		RawPayload: json.RawMessage(raw),
	}
}

// TestSuppressCommandRequiresWritePermission 验证无写权限的外部用户无法通过
// `@argus suppress` / `restore` 绕过权限门消音安全告警。
func TestSuppressCommandRequiresWritePermission(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "cg.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	plat := &commentGateProvider{collabs: []*gpmodel.Collaborator{{Username: "maintainer"}}}
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), map[string]provider.Provider{"gitea": plat})
	svc := &Service{
		Store: store,
		SDK:   sdk,
		Model: failingChatModel{err: errors.New("unused")},
		Cfg:   &config.Config{CommentGate: "collaborator", BotUsername: "argus"},
		Log:   logx.Nop(),
	}

	svc.HandleComment(context.Background(), makePRCommentEvent("outsider", "@argus suppress fp:abcdef12"), "deliv-sup-1")
	reply := plat.lastReply()
	if !strings.Contains(reply, commentcmd.GateDeniedText) {
		t.Fatalf("无写权限用户执行 suppress 必须被权限门拒绝，got reply=%q", reply)
	}
}

// TestAnswerCommentRedactsErrorReply 验证 QA 报错回帖必须经 logredact.Redact 脱敏，
// 严禁把明文 Bearer / glpat 等敏感凭据直接发上 PR 评论。
func TestAnswerCommentRedactsErrorReply(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "qa-redact.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	plat := &commentGateProvider{collabs: []*gpmodel.Collaborator{{Username: "dev"}}}
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), map[string]provider.Provider{"gitea": plat})
	svc := &Service{
		Store: store,
		SDK:   sdk,
		Model: failingChatModel{err: errors.New("upstream failed Authorization: Bearer sk-live-secret-987654321")},
		Cfg:   &config.Config{CommentGate: "open", CommentRouter: false, BotUsername: "argus"},
		Log:   logx.Nop(),
	}
	svc.HandleComment(context.Background(), makePRCommentEvent("dev", "@argus 这个改动有什么风险"), "deliv-qa-1")

	reply := plat.lastReply()
	if reply == "" {
		t.Fatal("QA 失败应有降级错误回帖")
	}
	if strings.Contains(reply, "sk-live-secret-987654321") {
		t.Fatalf("QA 报错回帖泄漏明文凭据: %q", reply)
	}
}
