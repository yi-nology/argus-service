// github_checks.go —— GitHub Checks API 的裸 HTTP 实现（G2 主路径）。
//
// 为什么裸 HTTP：go-git-platform 至 v0.113.0 只抽象了 CommitStatusManager，
// 没有 CheckRunsManager（创建/更新 check run + annotations）。与 argusctx
// sdkctx_checkruns.go 的读侧补位同款姿势——provider 未暴露面用窄接口 + 裸
// HTTP 诚实补位，不硬造「统一抽象」的假实现。
package platformcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/oagentkit/guardx/logredact"
	"github.com/oekit/logx"
	"github.com/oekit/pkg/httpjson"
)

// defaultGitHubAPI GitHub REST 根（测试经 APIBase 指到 httptest）。
const defaultGitHubAPI = "https://api.github.com"

// ghAPIVersion 跟 GitHub 当前 REST 版本（annotations 字段形态随版本定型）。
const ghAPIVersion = "2022-11-28"

// annotationsPerRequest GitHub 单次请求 annotations 上限（官方硬限 50）。
const annotationsPerRequest = 50

// checksMaxResponseBytes check run 应答体上限（正常应答仅 id/状态，1 MiB 足够）。
const checksMaxResponseBytes = 1 << 20

// defaultChecksHTTPClient 未注入 Client 时的缺省客户端：带总超时（不再用
// 无超时的 http.DefaultClient——外部 API 卡住会挂住审查主链路）。
var defaultChecksHTTPClient = &http.Client{Timeout: 30 * time.Second}

// GitHubChecks 实现 CheckPoster：POST /repos/{o}/{r}/check-runs 创建 check run，
// annotations 超一批时 PATCH 分批补挂（平台按批**追加**注解，分批顺序即最终顺序）。
type GitHubChecks struct {
	// Token 取当前有效 token（PAT 恒定返回；GitHub App 走安装 token 临期刷新
	// ——接线方包一层，例：sdk.GitHubAppToken）。空 token = 明确失败，弹回降级链。
	Token func(ctx context.Context) string
	// Client 可注入（测试/代理）；nil = http.DefaultClient。
	Client *http.Client
	// APIBase 缺省 https://api.github.com。
	APIBase string
	Log     logx.Logger
}

// NewGitHubChecks 组装 GitHub Checks 面。tokenFor 为 nil 时恒报无 token
// （只会走降级链——装配错误不该 panic 在审查主链路上）。
func NewGitHubChecks(tokenFor func(ctx context.Context) string, log logx.Logger) *GitHubChecks {
	return &GitHubChecks{Token: tokenFor, Log: log}
}

// ghCheckRunRequest create/update check run 请求体（字段名取 GitHub REST 契约）。
type ghCheckRunRequest struct {
	Name       string        `json:"name"`
	HeadSHA    string        `json:"head_sha,omitempty"` // update 时省略
	Status     string        `json:"status"`
	Conclusion string        `json:"conclusion"`
	DetailsURL string        `json:"details_url,omitempty"`
	Output     ghCheckOutput `json:"output"`
}

type ghCheckOutput struct {
	Title       string         `json:"title"`
	Summary     string         `json:"summary"`
	Annotations []ghAnnotation `json:"annotations,omitempty"`
}

// ghAnnotation 单条注解。start_line 必填（>=1）；单行意见 start=end。
type ghAnnotation struct {
	Path            string `json:"path"`
	StartLine       int    `json:"start_line"`
	EndLine         int    `json:"end_line"`
	AnnotationLevel string `json:"annotation_level"`
	Message         string `json:"message"`
	Title           string `json:"title,omitempty"`
}

// CreateCheckRun 实现 CheckPoster：创建 completed check run，annotations 分批。
// 整段（含分批 update）是**一次**逻辑副作用——调用方（PostReviewCheck）把它
// 锁在 effect 闸内：中途失败不返回「已创建」的成功态，避免闸放行后重试翻倍。
func (g *GitHubChecks) CreateCheckRun(ctx context.Context, owner, repo string, run CheckRun) (int64, error) {
	tok := ""
	if g.Token != nil {
		tok = g.Token(ctx)
	}
	if strings.TrimSpace(tok) == "" {
		return 0, fmt.Errorf("platformcheck: GitHub token 为空，无法创建 check run")
	}

	anns := make([]ghAnnotation, 0, len(run.Annotations))
	for _, a := range run.Annotations {
		// Line<=0 的意见不进注解（buildRun 已滤，这里是防御性兜底——
		// GitHub 对 start_line<1 直接 422，会连累整单 check run）。
		if a.Path == "" || a.Line <= 0 {
			continue
		}
		anns = append(anns, ghAnnotation{
			Path:            a.Path,
			StartLine:       a.Line,
			EndLine:         a.Line,
			AnnotationLevel: annotationLevelFor(a.Severity),
			Message:         clampRunes(a.Message, maxAnnotationMessage),
			Title:           a.Title,
		})
	}

	batches := chunkAnnotations(anns, annotationsPerRequest)
	first := ghCheckRunRequest{
		Name:       run.Name,
		HeadSHA:    run.HeadSHA,
		Status:     "completed",
		Conclusion: run.Conclusion,
		DetailsURL: run.DetailsURL,
		Output: ghCheckOutput{
			Title:       run.Title,
			Summary:     run.Summary,
			Annotations: batches[0],
		},
	}
	id, err := g.create(ctx, owner, repo, first)
	if err != nil {
		return 0, err
	}
	// 后续批走 update（按 ID 不再走闸——同 poster「按 ID 的 update 不走闸」纪律）。
	// 批注失败只降级记日志：check run 本体已在，缺的注解在总结评论里仍有全文，
	// 为补挂注解而把整次创建判失败会让闸重放出重复 check run。
	for i := 1; i < len(batches); i++ {
		upd := ghCheckRunRequest{
			Status:     "completed",
			Conclusion: run.Conclusion,
			Output:     ghCheckOutput{Title: run.Title, Summary: run.Summary, Annotations: batches[i]},
		}
		if uerr := g.update(ctx, owner, repo, id, upd); uerr != nil {
			if g.Log != nil {
				g.Log.Warn("argus.platformcheck.annotations_batch_failed",
					"check_run_id", id, "batch", i, "error", uerr.Error())
			}
		}
	}
	return id, nil
}

// create POST /repos/{o}/{r}/check-runs。
func (g *GitHubChecks) create(ctx context.Context, owner, repo string, req ghCheckRunRequest) (int64, error) {
	var resp struct {
		ID int64 `json:"id"`
	}
	if err := g.call(ctx, http.MethodPost,
		fmt.Sprintf("%s/repos/%s/%s/check-runs", g.apiBase(), owner, repo), req, &resp); err != nil {
		return 0, err
	}
	if resp.ID <= 0 {
		return 0, fmt.Errorf("platformcheck: check run 创建响应缺 id")
	}
	return resp.ID, nil
}

// update PATCH /repos/{o}/{r}/check-runs/{id}（补挂 annotations 批）。
func (g *GitHubChecks) update(ctx context.Context, owner, repo string, id int64, req ghCheckRunRequest) error {
	return g.call(ctx, http.MethodPatch,
		fmt.Sprintf("%s/repos/%s/%s/check-runs/%d", g.apiBase(), owner, repo, id), req, nil)
}

// call 一次 JSON 请求：Bearer 鉴权 + GitHub 版本头；非 2xx 带响应体上抛错误。
func (g *GitHubChecks) call(ctx context.Context, method, url string, body, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("platformcheck: check run 请求编码失败: %w", err)
	}
	hc := g.Client
	if hc == nil {
		hc = defaultChecksHTTPClient
	}
	resp, err := httpjson.DoRaw(ctx, hc, httpjson.Request{
		Method: method,
		URL:    url,
		Body:   raw,
		Header: func(h http.Header) {
			h.Set("Accept", "application/vnd.github+json")
			h.Set("X-GitHub-Api-Version", ghAPIVersion)
			h.Set("Content-Type", "application/json")
			h.Set("User-Agent", "argus-review") // GitHub 强制要求 User-Agent
			h.Set("Authorization", "Bearer "+g.Token(ctx))
		},
	}, checksMaxResponseBytes)
	if err != nil {
		return fmt.Errorf("platformcheck: check run 请求失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 错误体可能回显请求细节——logredact 脱敏后再进 error（日志/告警面可见）。
		return fmt.Errorf("platformcheck: check run http %d: %s", resp.StatusCode, clampRunes(logredact.Redact(string(resp.Body)), 400))
	}
	if resp.Truncated {
		return fmt.Errorf("platformcheck: check run 响应超过 %d 字节上限", checksMaxResponseBytes)
	}
	if out != nil && len(resp.Body) > 0 {
		if err := json.Unmarshal(resp.Body, out); err != nil {
			return fmt.Errorf("platformcheck: check run 响应解码失败: %w", err)
		}
	}
	return nil
}

func (g *GitHubChecks) apiBase() string {
	if g.APIBase != "" {
		return g.APIBase
	}
	return defaultGitHubAPI
}

// chunkAnnotations 按平台单请求上限分批；空注解也返回一批（空批=无 annotations
// 的 create，让结论本体照常落上）。
func chunkAnnotations(anns []ghAnnotation, size int) [][]ghAnnotation {
	if size <= 0 {
		size = annotationsPerRequest
	}
	if len(anns) == 0 {
		return [][]ghAnnotation{{}}
	}
	var out [][]ghAnnotation
	for len(anns) > 0 {
		n := min(size, len(anns))
		out = append(out, anns[:n])
		anns = anns[n:]
	}
	return out
}
