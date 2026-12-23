package argusctx

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/oekit/pkg/httpjson"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
	gitcode "github.com/yi-nology/go-gitcode"

	"github.com/yi-nology/argus/internal/waitctx"
)

// gitcodeMaxResponseBytes GitCode 裸 HTTP 补面（评论列表/注释端点）应答上限。
const gitcodeMaxResponseBytes = 1 << 20

// ---------- CR / diff / issue / file ----------

// call 平台调用的单源样板（v3.64.0，此前 12 个方法各写一遍）：Provider 解析 →
// bound ctx（SDK 调用超时）→ 执行。
func call[T any](s *SDKCtx, ctx context.Context, platform string,
	fn func(ctx context.Context, p provider.Provider) (T, error)) (T, error) {
	p, err := s.ProviderFor(ctx, platform) // #90 租户凭证：ctx 租户覆盖优先
	if err != nil {
		var zero T
		return zero, err
	}
	ctx, cancel := s.bound(ctx)
	defer cancel()
	return fn(ctx, p)
}

// callIface 带能力接口断言的调用：断言失败 = unsupportedErr（断言在 bound 之后，
// 与既有方法顺序一致）。
func callIface[I any, T any](s *SDKCtx, ctx context.Context, platform, iface string,
	fn func(ctx context.Context, cap I) (T, error)) (T, error) {
	return call(s, ctx, platform, func(ctx context.Context, p provider.Provider) (T, error) {
		cap, ok := p.(I)
		if !ok {
			var zero T
			return zero, unsupportedErr(platform, iface)
		}
		return fn(ctx, cap)
	})
}

// call2 call 的双返回值变体（如 ListCRs 的 (items, total)）。
func call2[T1, T2 any](s *SDKCtx, ctx context.Context, platform string,
	fn func(ctx context.Context, p provider.Provider) (T1, T2, error)) (T1, T2, error) {
	p, err := s.ProviderFor(ctx, platform) // #90 租户凭证：ctx 租户覆盖优先
	if err != nil {
		var z1 T1
		var z2 T2
		return z1, z2, err
	}
	ctx, cancel := s.bound(ctx)
	defer cancel()
	return fn(ctx, p)
}

// GetCR 拉取 PR 详情。
func (s *SDKCtx) GetCR(ctx context.Context, platform, owner, repo, number string) (*model.ChangeRequest, error) {
	cr, err := call(s, ctx, platform, func(ctx context.Context, p provider.Provider) (*model.ChangeRequest, error) {
		return p.GetCR(ctx, owner, repo, number)
	})
	if err != nil || cr == nil {
		return cr, err
	}
	// gitcode HeadSHA 补齐（v9.10.4）：SDK go-git-platform v1.2.0 的 gitcode
	// 适配器 convertPullRequest 漏映射 HeadSHA（只写 SourceBranch；github/
	// gitlab/gitee 均有）。head 空会让 workcopy 克隆、OCR、影响面全部跳过
	// （20 环境 PR#580 实测「无 head SHA」）。用平台 client 直读 head.sha 补。
	if cr.HeadSHA == "" && platform == "gitcode" {
		if sha := gitcodeHeadSHA(s, ctx, owner, repo, number); sha != "" {
			cr.HeadSHA = sha
		}
	}
	return cr, nil
}

// gitcodeHeadSHA 直读 GitCode PR 的 head.sha（兜底补齐用；失败只告警）。
func gitcodeHeadSHA(s *SDKCtx, ctx context.Context, owner, repo, number string) (sha string) {
	// 钩子可能未装配（NewSDKCtxStubbed/自建 SDKCtx）：与 commentID/noteRequest
	// 同口径 fail-soft，不能让 nil func 调用 panic 整个 GetCR（2026-12-05 审计）。
	if s == nil || s.platformBase == nil || s.rawTokenFor == nil {
		return ""
	}
	n, err := strconv.Atoi(number)
	if err != nil {
		return ""
	}
	base, skipTLS := s.platformBase("gitcode")
	if base == "" {
		base = "https://api.gitcode.com/api/v5"
	}
	tok := s.rawTokenFor("gitcode")
	if tok == "" {
		return ""
	}
	cli := gitcode.NewClientWithBaseURL(base, tok)
	if skipTLS {
		cli.SetHTTPClient(&http.Client{Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // 平台显式要求
		}})
	}
	pr, err := cli.GetPullRequest(ctx, owner, repo, n)
	if err != nil || pr == nil || pr.Head == nil {
		s.log.Warn("argus.sdkctx.gitcode_head_backfill_failed", "repo", owner+"/"+repo,
			"number", number, "error", fmt.Sprintf("%v", err))
		return ""
	}
	return pr.Head.SHA
}

// gitcodeCommentID 把 GitCode 创建评论返回的 32 位 hex（实为 discussion_id）
// 解析为平台数字评论 ID：列出 PR 评论并按 discussion_id 匹配（列表接口的 id
// 是 int64，删除/更新端点也只认这个数字 ID）。
// 刚创建的评论可能尚未进入列表，有限重试；失败返回 0，由调用方回退合成锚点。
func gitcodeCommentID(s *SDKCtx, ctx context.Context, owner, repo, number, discussionID string) int64 {
	if discussionID == "" || s.platformBase == nil || s.rawTokenFor == nil {
		return 0
	}
	n, err := strconv.Atoi(number)
	if err != nil {
		return 0
	}
	base, skipTLS := s.platformBase("gitcode")
	if base == "" {
		base = "https://api.gitcode.com/api/v5"
	}
	tok := s.rawTokenFor("gitcode")
	if tok == "" {
		return 0
	}
	hc := &http.Client{Timeout: 15 * time.Second}
	if skipTLS {
		hc.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // 平台显式要求
	}
	type gcComment struct {
		ID           int64  `json:"id"`
		DiscussionID string `json:"discussion_id"`
	}
	for attempt := 0; attempt < 3; attempt++ {
		for page := 1; page <= 10; page++ {
			u := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/comments?per_page=100&page=%d",
				strings.TrimRight(base, "/"), owner, repo, n, page)
			raw, derr := httpjson.DoRaw(ctx, hc, httpjson.Request{
				Method: http.MethodGet,
				URL:    u,
				Header: func(h http.Header) { h.Set("Authorization", "Bearer "+tok) },
			}, gitcodeMaxResponseBytes)
			if derr != nil || raw.StatusCode != http.StatusOK || raw.Truncated {
				break
			}
			var comments []gcComment
			if derr := json.Unmarshal(raw.Body, &comments); derr != nil {
				break
			}
			for _, c := range comments {
				if c.ID > 0 && c.DiscussionID == discussionID {
					return c.ID
				}
			}
			if len(comments) < 100 {
				break
			}
		}
		if waitctx.Sleep(ctx, 300*time.Millisecond) != nil {
			return 0
		}
	}
	return 0
}

// gitcodeNoteRequest 直接调用 GitCode PR 注释端点 /pulls/comments/{id}。
// PR note 的更新/删除只能走该路径：SDK 的 issues 路径对 PR note 返回
// 「Note type is not correct」。返回 HTTP 状态码；网络/构造失败返回 0。
func gitcodeNoteRequest(s *SDKCtx, ctx context.Context, method, owner, repo, commentID, body string) int {
	if s.platformBase == nil || s.rawTokenFor == nil {
		return 0
	}
	base, skipTLS := s.platformBase("gitcode")
	if base == "" {
		base = "https://api.gitcode.com/api/v5"
	}
	tok := s.rawTokenFor("gitcode")
	if tok == "" {
		return 0
	}
	hc := &http.Client{Timeout: 15 * time.Second}
	if skipTLS {
		hc.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // 平台显式要求
	}
	var payload []byte
	if body != "" {
		payload, _ = json.Marshal(map[string]string{"body": body})
	}
	u := fmt.Sprintf("%s/repos/%s/%s/pulls/comments/%s", strings.TrimRight(base, "/"), owner, repo, commentID)
	raw, err := httpjson.DoRaw(ctx, hc, httpjson.Request{
		Method: method,
		URL:    u,
		Body:   payload,
		Header: func(h http.Header) {
			h.Set("Authorization", "Bearer "+tok)
			if body != "" {
				h.Set("Content-Type", "application/json")
			}
		},
	}, gitcodeMaxResponseBytes)
	if err != nil {
		return 0
	}
	return raw.StatusCode
}

// CreateCR 创建 PR/MR（v7.0 Verified Fix Loop 阶段 2：修复分支开 PR）。
// Provider 接口内嵌 ChangeRequestManager（全平台必有），直连 call 无需能力断言。
func (s *SDKCtx) CreateCR(ctx context.Context, platform string, opts provider.CreateCROptions) (*model.ChangeRequest, error) {
	return call(s, ctx, platform, func(ctx context.Context, p provider.Provider) (*model.ChangeRequest, error) {
		return p.CreateCR(ctx, opts)
	})
}

// GetCRDiff 拉取 PR diff（结构化文件 + 原始 unified diff）。
func (s *SDKCtx) GetCRDiff(ctx context.Context, platform, owner, repo, number string) (*model.MergeDiff, error) {
	return call(s, ctx, platform, func(ctx context.Context, p provider.Provider) (*model.MergeDiff, error) {
		return p.GetCRDiff(ctx, owner, repo, number)
	})
}

// ListCRs 列出仓库 PR（轮询兜底任务源用）。
// v0.94.0 起 SDK total 语义显式化（*int：nil=平台未提供权威总数）——
// 本包装保持 int 返回面不变（消费方仅 poller 且丢弃 total），nil 归 0。
//
// GitCode 补齐：SDK 适配器 convertPullRequest 漏映射 HeadSHA（与 GetCR 同源
// 缺陷，v9.10.4 实测），ListCRs 结果 head 恒空会让轮询兜底静默零建任务
// （poller 对空 head 跳过）。逐条用 GetCR（内含 gitcodeHeadSHA 兜底）回填；
// 回填失败保留空值，由 poller 统一计数告警，不再无声无息。
func (s *SDKCtx) ListCRs(ctx context.Context, platform string, opts provider.ListCROptions) ([]*model.ChangeRequest, int, error) {
	items, total, err := call2(s, ctx, platform, func(ctx context.Context, p provider.Provider) ([]*model.ChangeRequest, *int, error) {
		return p.ListCRs(ctx, opts)
	})
	if err == nil && platform == "gitcode" {
		for _, cr := range items {
			if cr == nil || cr.HeadSHA != "" || cr.Number == "" {
				continue
			}
			full, gerr := s.GetCR(ctx, platform, opts.Owner, opts.Repo, cr.Number)
			if gerr != nil || full == nil || full.HeadSHA == "" {
				continue // poller 层统一告警计数（head_sha_empty）
			}
			cr.HeadSHA = full.HeadSHA
		}
	}
	if total == nil {
		return items, 0, err
	}
	return items, *total, err
}

// GetRepo 拉取仓库信息（默认分支）。
func (s *SDKCtx) GetRepo(ctx context.Context, platform, owner, repo string) (*model.PlatformRepo, error) {
	return call(s, ctx, platform, func(ctx context.Context, p provider.Provider) (*model.PlatformRepo, error) {
		return p.GetRepo(ctx, owner, repo)
	})
}

// unsupportedErr 平台不支持某接口的统一错误。
func unsupportedErr(platform, iface string) error {
	return fmt.Errorf("sdkctx: 平台 %s 不支持 %s", platform, iface)
}

// GetFileContent 读仓库文件（ref=分支/tag/SHA）。仓库配置只从默认分支读（§3.4 红线 1）。
func (s *SDKCtx) GetFileContent(ctx context.Context, platform, owner, repo, path, ref string) (string, error) {
	return callIface(s, ctx, platform, "FileManager",
		func(ctx context.Context, fm provider.FileManager) (string, error) {
			return fm.GetFileContent(ctx, owner, repo, path, ref)
		})
}

// GetIssue 读 issue（需求源）。
func (s *SDKCtx) GetIssue(ctx context.Context, platform, owner, repo, number string) (*model.Issue, error) {
	return callIface(s, ctx, platform, "IssueManager",
		func(ctx context.Context, im provider.IssueManager) (*model.Issue, error) {
			return im.GetIssue(ctx, owner, repo, number)
		})
}

// ListIssueComments 列 issue/PR 评论。v3.92.0：NoteManager（MR Notes API）
// 优先——GitLab 的 MR 与 issue 是两个 iid 命名空间，IssueManager 的评论方法
// 对 MR 必 404；GitHub/Gitea 等 issue 即 PR 的平台无 NoteManager，走原路。
func (s *SDKCtx) ListIssueComments(ctx context.Context, platform, owner, repo, number string) ([]*model.IssueComment, error) {
	return listIssueComments(s, ctx, platform, owner, repo, number)
}

// CreateIssueComment 发总结评论。
// 优先使用 DiffManager.CreateNote（MR Notes API），因为 Argus 任务对象全部是 CR/PR，
// GitLab 的 IssueManager.CreateIssueComment 走 Issues Notes API 会 404。
// 回退到 IssueManager 仅当平台不实现 DiffManager（如纯 Issue 场景）。
func (s *SDKCtx) CreateIssueComment(ctx context.Context, platform, owner, repo, number, body string) (*model.IssueComment, error) {
	return createIssueComment(s, ctx, platform, owner, repo, number, body)
}

// AddIssueCommentReaction 给评论加表情回应（v5.3.0 即时回执 👀）。
// 能力可选（ReactionManager）：不支持的平台返回 unsupported，调用方 best-effort 吞掉。
func (s *SDKCtx) AddIssueCommentReaction(ctx context.Context, platform, owner, repo string,
	commentID int64, emoji string) error {
	return addIssueCommentReaction(s, ctx, platform, owner, repo, commentID, emoji)
}

// ListCollaborators 列出仓库协作者（v5.3.0 评论指令权限门控）。
// 能力可选（CollaboratorManager）：不支持的平台返回 unsupported，门控侧 fail-open
// 并留痕（平台差异不能把评论链路整个堵死）。
func (s *SDKCtx) ListCollaborators(ctx context.Context, platform, owner, repo string) ([]*model.Collaborator, error) {
	return callIface(s, ctx, platform, "CollaboratorManager",
		func(ctx context.Context, cm provider.CollaboratorManager) ([]*model.Collaborator, error) {
			return cm.ListCollaborators(ctx, owner, repo)
		})
}

// UpdateIssueComment 更新总结评论。v3.92.0 路由序：NoteManager（MR Notes
// API，GitLab 真·原地更新）→ IssueManager（GitHub/Gitea 等 issue 即 PR 的
// 平台）→ v3.91.2 的 DiffManager 原子换新兜底（先 CreateNote 后 DeleteNote，
// 返回新 ID，调用方经 repointIfSwapped 回写缓存）。
func (s *SDKCtx) UpdateIssueComment(ctx context.Context, platform, owner, repo, number string, commentID int64, body string) (*model.IssueComment, error) {
	return updateIssueComment(s, ctx, platform, owner, repo, number, commentID, body)
}

// CreateReview 提交行内评论 review。
func (s *SDKCtx) CreateReview(ctx context.Context, platform, owner, repo, number string, opts provider.CreateReviewOptions) (*model.ReviewResult, error) {
	opts = maskReviewOptions(opts) // v6.16.0 出站值面 PII 脱敏（总评+行内全包）
	return callIface(s, ctx, platform, "ReviewManager",
		func(ctx context.Context, rm provider.ReviewManager) (*model.ReviewResult, error) {
			return rm.CreateReview(ctx, owner, repo, number, opts)
		})
}

// ListReviews 列出 PR 的评审记录（poster 评审幂等锚点用）。
func (s *SDKCtx) ListReviews(ctx context.Context, platform, owner, repo, number string) ([]model.Review, error) {
	return callIface(s, ctx, platform, "ReviewManager",
		func(ctx context.Context, rm provider.ReviewManager) ([]model.Review, error) {
			return rm.ListReviews(ctx, owner, repo, number)
		})
}

// DeleteIssueComment 删除一条评论（v5.4.7 总结评论轮换浮顶的删除面）。
// 走 DiffManager.DeleteNote（GitLab MR Notes API；UpdateIssueComment 的
// v3.92.0 换新兜底已实弹该面；provider.IssueManager 接口无删除方法）。
// 平台未实现 DiffManager 时报错，由调用方降级原地更新（不阻断回帖主链）。
func (s *SDKCtx) DeleteIssueComment(ctx context.Context, platform, owner, repo, number string, commentID int64) error {
	return deleteIssueComment(s, ctx, platform, owner, repo, number, commentID)
}
