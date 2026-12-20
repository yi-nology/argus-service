package argusctx

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// noteID64 把平台不透明的字符串评论 ID 归一为稳定的正整数锚点。
// GitCode 的 note ID 是 32 位十六进制串（v9.10.2 实测），argus 全链以 int64
// comment_id 为幂等锚点（poster_effect 要求 >0、副作用标记 json 同形）——
// 整型契约无法承载时以 SHA-256 前缀合成：同串恒同值、恒为正、跨重启稳定。
// 已知取舍：按合成 ID 回填 UpdateNote 会得到不存在的十进制 ID（平台侧 404），
// 更新按既有降级链回落「重建评论」——重复总结评论风险可接受，好过整任务失败。
func noteID64(noteID string) int64 {
	sum := sha256.Sum256([]byte(noteID))
	v := int64(binary.BigEndian.Uint64(sum[:8]) & 0x7fffffffffffffff)
	if v == 0 {
		v = 1
	}
	return v
}

// listIssueComments 实现 SDKCtx.ListIssueComments（评论读取）。
// 两路都失败时用 errors.Join 保留主路（NoteManager）错误：旧实现只回传
// IssueManager 的回退错误（GitLab MR 走 Issues API 必 404），把主路的真实
// 故障（超时/5xx/权限）覆盖成误导性的 404。
func listIssueComments(s *SDKCtx, ctx context.Context, platform, owner, repo, number string) ([]*model.IssueComment, error) {
	c, noteErr := callIface(s, ctx, platform, "NoteManager",
		func(ctx context.Context, nm provider.NoteManager) ([]*model.IssueComment, error) {
			return nm.ListNotes(ctx, owner, repo, number)
		})
	if noteErr == nil {
		return c, nil
	}
	c, issueErr := callIface(s, ctx, platform, "IssueManager",
		func(ctx context.Context, im provider.IssueManager) ([]*model.IssueComment, error) {
			return im.ListIssueComments(ctx, owner, repo, number)
		})
	if issueErr == nil {
		return c, nil
	}
	if strings.Contains(noteErr.Error(), "不支持 NoteManager") {
		return nil, issueErr
	}
	return nil, errors.Join(noteErr, issueErr)
}

// createIssueComment 实现 SDKCtx.CreateIssueComment（评论创建）。
func createIssueComment(s *SDKCtx, ctx context.Context, platform, owner, repo, number, body string) (*model.IssueComment, error) {
	body = maskOutboundPII(body) // v6.16.0 出站值面 PII 脱敏（choke point 单点）
	return call(s, ctx, platform, func(ctx context.Context, p provider.Provider) (*model.IssueComment, error) {
		// 走 DiffManager.CreateNote（MR Notes API）——所有 CR 评论都走这里。
		// 失败必须原样上抛：不能再回退 IssueManager（其 Issues Notes API 对
		// GitLab MR 必 404），否则主路真实错误（超时/5xx/405 等）被覆盖成
		// 误导性的 404，还会被 classifyUserFailure 误判 noRetry（43 线上 404
		// 掩盖主路故障实录）。IssueManager 仅在平台不实现 DiffManager 时兜底。
		if dm, ok := p.(provider.DiffManager); ok {
			noteID, err := dm.CreateNote(ctx, owner, repo, number, body)
			if err != nil {
				return nil, err
			}
			// GitCode 创建响应返回的是 32 位 hex（discussion_id 系），不是列表/删除端点
			// 认的数字 ID：先按 discussion_id 反查数字 ID，查不到才合成稳定锚点。
			id, perr := strconv.ParseInt(noteID, 10, 64)
			if perr != nil {
				if platform == "gitcode" {
					id = gitcodeCommentID(s, ctx, owner, repo, number, noteID)
				}
				if id == 0 {
					id = noteID64(noteID)
				}
				s.log.Warn("argus.sdkctx.note_id_synthesized", "platform", platform,
					"note_id", noteID, "resolved_id", id)
			}
			return &model.IssueComment{ID: id, Body: body}, nil
		}
		// 平台不实现 DiffManager：IssueManager（Issue 评论 API）唯一路径
		im, ok := p.(provider.IssueManager)
		if !ok {
			return nil, fmt.Errorf("sdkctx: 平台 %s 不支持 DiffManager 也不支持 IssueManager", platform)
		}
		return im.CreateIssueComment(ctx, owner, repo, number, body)
	})
}

// addIssueCommentReaction 实现 SDKCtx.AddIssueCommentReaction（评论表情回应）。
func addIssueCommentReaction(s *SDKCtx, ctx context.Context, platform, owner, repo string,
	commentID int64, emoji string) error {
	_, err := callIface(s, ctx, platform, "ReactionManager",
		func(ctx context.Context, rm provider.ReactionManager) (*model.Reaction, error) {
			return rm.AddIssueCommentReaction(ctx, owner, repo, commentID, emoji)
		})
	return err
}

// updateIssueComment 实现 SDKCtx.UpdateIssueComment（评论更新路由）。
func updateIssueComment(s *SDKCtx, ctx context.Context, platform, owner, repo, number string, commentID int64, body string) (*model.IssueComment, error) {
	body = maskOutboundPII(body) // v6.16.0 出站值面 PII 脱敏（choke point 单点）
	// GitCode PR note 只能走 /pulls/comments/{id}（issues 路径报 Note type 不符）。
	if platform == "gitcode" && commentID > 0 {
		if code := gitcodeNoteRequest(s, ctx, http.MethodPatch, owner, repo, strconv.FormatInt(commentID, 10), body); code >= 200 && code < 300 {
			return &model.IssueComment{ID: commentID, Body: body}, nil
		} else if code != 0 {
			s.log.Warn("argus.sdkctx.gitcode_note_update_failed", "comment_id", commentID, "status", code)
		}
	}
	if c, err := callIface(s, ctx, platform, "NoteManager",
		func(ctx context.Context, nm provider.NoteManager) (*model.IssueComment, error) {
			return nm.UpdateNote(ctx, owner, repo, number, strconv.FormatInt(commentID, 10), body)
		}); err == nil {
		return c, nil
	}
	c, err := callIface(s, ctx, platform, "IssueManager",
		func(ctx context.Context, im provider.IssueManager) (*model.IssueComment, error) {
			return im.UpdateIssueComment(ctx, owner, repo, number, commentID, body)
		})
	if err == nil {
		return c, nil
	}
	fallback, ferr := call(s, ctx, platform, func(ctx context.Context, p provider.Provider) (*model.IssueComment, error) {
		dm, ok := p.(provider.DiffManager)
		if !ok {
			return nil, err
		}
		nid, cerr := dm.CreateNote(ctx, owner, repo, number, body)
		if cerr != nil {
			s.log.Warn("argus.sdkctx.update_swap_create_failed", "platform", platform, "error", cerr.Error())
			return nil, err
		}
		newID, perr := strconv.ParseInt(nid, 10, 64)
		if perr != nil {
			// 换新响应同 CreateNote：GitCode hex 先反查数字 ID，失败再合成锚点——
			// 留 0 会被 poster 判「副作用结果缺 comment_id」整任务 failed。
			if platform == "gitcode" {
				newID = gitcodeCommentID(s, ctx, owner, repo, number, nid)
			}
			if newID == 0 {
				newID = noteID64(nid)
			}
			s.log.Warn("argus.sdkctx.note_id_synthesized", "platform", platform,
				"note_id", nid, "resolved_id", newID, "error", perr.Error())
		}
		if derr := func() error {
			if platform == "gitcode" {
				code := gitcodeNoteRequest(s, ctx, http.MethodDelete, owner, repo, strconv.FormatInt(commentID, 10), "")
				if code >= 200 && code < 300 {
					return nil
				}
				return fmt.Errorf("gitcode delete note http %d", code)
			}
			return dm.DeleteNote(ctx, owner, repo, number, strconv.FormatInt(commentID, 10))
		}(); derr != nil {
			s.log.Warn("argus.sdkctx.update_swap_delete_failed", "platform", platform,
				"comment_id", commentID, "error", derr.Error())
		}
		return &model.IssueComment{ID: newID, Body: body}, nil
	})
	if ferr == nil {
		return fallback, nil
	}
	return c, err
}

// deleteIssueComment 实现 SDKCtx.DeleteIssueComment（评论删除面）。
func deleteIssueComment(s *SDKCtx, ctx context.Context, platform, owner, repo, number string, commentID int64) error {
	// GitCode PR note 只能走 /pulls/comments/{id}（issues 路径报 Note type 不符）。
	if platform == "gitcode" && commentID > 0 {
		if code := gitcodeNoteRequest(s, ctx, http.MethodDelete, owner, repo, strconv.FormatInt(commentID, 10), ""); code >= 200 && code < 300 {
			return nil
		} else if code != 0 {
			s.log.Warn("argus.sdkctx.gitcode_note_delete_failed", "comment_id", commentID, "status", code)
		}
	}
	// 主路：IssueManager.DeleteIssueComment（gp#33 → v0.114.0 收编；GitLab/腾讯
	// 工蜂 route through issue，七平台全覆盖）；DiffManager.DeleteNote 兜底保留
	// （旧版本地板兼容，argus go.mod 已 v0.114 主路恒命中）。
	if _, err := callIface(s, ctx, platform, "IssueManager",
		func(ctx context.Context, im provider.IssueManager) (bool, error) {
			return true, im.DeleteIssueComment(ctx, owner, repo, number, commentID)
		}); err == nil {
		return nil
	}
	_, err := call(s, ctx, platform, func(ctx context.Context, p provider.Provider) (bool, error) {
		dm, ok := p.(provider.DiffManager)
		if !ok {
			return false, fmt.Errorf("platform %s: 无评论删除面（IssueManager/DiffManager 均未实现）", platform)
		}
		if derr := dm.DeleteNote(ctx, owner, repo, number, strconv.FormatInt(commentID, 10)); derr != nil {
			return false, derr
		}
		return true, nil
	})
	return err
}
