// fromplugin_digest.go —— PluginHarness 的请求摘要与用量映射（V13.1）。
package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/yi-nology/argus/internal/plugin"
)

func usageFromPlugin(u *plugin.HarnessUsage) Usage {
	if u == nil {
		return Usage{}
	}
	return Usage{
		Reported:     u.Reported,
		InputTokens:  u.InputTokens,
		OutputTokens: u.OutputTokens,
		ToolCalls:    u.ToolCalls,
	}
}

// digestArtifactKeys 参与请求摘要的 artifact 白名单：只含影响执行语义的
// 稳定配置；workcopy_dir/impact_view 等运行期路径与快照不进摘要（同任务
// 重试会变化，误判成不同请求会破坏幂等）。
var digestArtifactKeys = []string{
	plugin.ArtifactBotInstructions,
	plugin.ArtifactBotSlug,
	plugin.ArtifactBotVersion,
	plugin.ArtifactBotGateMode,
	plugin.ArtifactBotTimeoutSeconds,
	plugin.ArtifactBotReviewN,
	plugin.ArtifactBotOverride,
	plugin.ArtifactWorkflowSlug,
	plugin.ArtifactWorkflowVersion,
	plugin.ArtifactWorkflowInput,
	"workflow_step",
	plugin.ArtifactRequirementSpec,
	plugin.ArtifactDelegatedMode,
	plugin.ArtifactRequirementBaseline,
	plugin.ArtifactReviewScope,
}

// requestIdentity 参与幂等摘要的请求视图（AttemptID/Timeout 是调度属性，
// 不构成不同请求）。
type requestIdentity struct {
	TaskID      string                  `json:"task_id,omitempty"`
	Kind        string                  `json:"kind,omitempty"`
	Platform    string                  `json:"platform,omitempty"`
	Owner       string                  `json:"owner,omitempty"`
	Repo        string                  `json:"repo,omitempty"`
	Number      string                  `json:"number,omitempty"`
	HeadSHA     string                  `json:"head_sha,omitempty"`
	BaseBranch  string                  `json:"base_branch,omitempty"`
	HeadBranch  string                  `json:"head_branch,omitempty"`
	Prompt      string                  `json:"prompt,omitempty"`
	SessionID   string                  `json:"session_id,omitempty"`
	BodySHA256  string                  `json:"body_sha256,omitempty"`
	DiffSHA256  string                  `json:"diff_sha256,omitempty"`
	Requirement *plugin.RequirementSpec `json:"requirement,omitempty"`
	Artifacts   map[string]string       `json:"artifacts,omitempty"`
}

// requestDigest 计算请求摘要（稳定字段 + 语义相关 artifact）。
func requestDigest(req Request) string {
	id := requestIdentity{
		TaskID:      req.Task.ID,
		Kind:        req.Task.Kind,
		Platform:    req.Task.PR.Platform,
		Owner:       req.Task.PR.Owner,
		Repo:        req.Task.PR.Repo,
		Number:      req.Task.PR.Number,
		HeadSHA:     req.Task.PR.HeadSHA,
		BaseBranch:  req.Task.PR.BaseBranch,
		HeadBranch:  req.Task.PR.HeadBranch,
		Prompt:      req.Prompt,
		SessionID:   req.SessionID,
		Requirement: req.Task.Requirement,
		Artifacts:   stableArtifacts(req.Task.Artifacts),
	}
	id.BodySHA256 = sha256Hex(req.Task.PR.Body)
	if req.Task.Diff != nil {
		id.DiffSHA256 = sha256Hex(req.Task.Diff.Text)
	}
	raw, err := json.Marshal(id)
	if err != nil {
		return fmt.Sprintf("%s|%s|%s/%s/%s#%s|%s", id.TaskID, id.Kind,
			id.Platform, id.Owner, id.Repo, id.Number, id.HeadSHA)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func stableArtifacts(arts map[string]string) map[string]string {
	if len(arts) == 0 {
		return nil
	}
	out := make(map[string]string, len(digestArtifactKeys))
	for _, k := range digestArtifactKeys {
		if v := arts[k]; v != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
