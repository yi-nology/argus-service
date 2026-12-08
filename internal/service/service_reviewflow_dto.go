// service_reviewflow_dto.go —— Review Workflow 配置解析/信任锚校验/IDL 投影。
package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/reviewflow"
	"github.com/yi-nology/argus/internal/storage"
)

// reviewWorkflowParseConfig 严格解析配置体（未知字段/DAG/越界一律拒绝）。
func reviewWorkflowParseConfig(body []byte) (reviewflow.Config, error) {
	cfg, err := reviewflow.ParseConfig(body)
	if err != nil {
		return reviewflow.Config{}, err
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return reviewflow.Config{}, err
	}
	return cfg, nil
}

// reviewWorkflowCanonicalJSON 规范化快照（Normalize + Validate + 稳定字段序）。
func reviewWorkflowCanonicalJSON(cfg reviewflow.Config) (string, error) {
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// reviewWorkflowValidateBots 信任锚：每个步骤引用的 Bot 必须同租户已发布，
// 且其 harness 生效启用；V13-a 只接受 native Bot（delegated 单 Harness 全量
// 审查不适合作为步骤，留待后续编排扩展）。
func reviewWorkflowValidateBots(s *Service, ctx context.Context, cfg reviewflow.Config) (int, string) {
	for i := range cfg.Steps {
		st := cfg.Steps[i]
		rb, err := s.Store.GetReviewBotBySlug(ctx, st.Bot)
		if err != nil {
			return http.StatusBadRequest, fmt.Sprintf("step %q 引用 Bot %q 不存在", st.ID, st.Bot)
		}
		if rb.Status != bot.StatusPublished || rb.CurrentVersion == 0 {
			return http.StatusConflict, fmt.Sprintf("step %q 引用 Bot %q 未发布（status=%s）", st.ID, st.Bot, rb.Status)
		}
		version := rb.CurrentVersion
		if st.BotVersion > 0 {
			version = st.BotVersion
		}
		snap, err := s.Store.GetReviewBotVersion(ctx, rb.ID, version)
		if err != nil {
			return http.StatusBadRequest, fmt.Sprintf("step %q 引用 Bot %q 的 v%d 快照不存在", st.ID, st.Bot, version)
		}
		bcfg, err := bot.ParseConfig([]byte(snap.ConfigJSON))
		if err != nil {
			return http.StatusConflict, fmt.Sprintf("step %q 的 Bot %q 配置非法", st.ID, st.Bot)
		}
		bcfg.Normalize()
		if bcfg.EffectiveExecutionMode() != bot.ExecutionNative {
			return http.StatusBadRequest, fmt.Sprintf("step %q 的 Bot %q 是 delegated 模式，V13-a 工作流只接受 native Bot", st.ID, st.Bot)
		}
		if status, msg := reviewBotValidateHarness(s, ctx, bcfg); status != 0 {
			return status, fmt.Sprintf("step %q 的 Bot %q: %s", st.ID, st.Bot, msg)
		}
	}
	return 0, ""
}

// reviewWorkflowConfigFromStorage 存储行还原配置（JSON 列空 = 零值；不校验）。
func reviewWorkflowConfigFromStorage(wf *storage.ReviewWorkflow) (reviewflow.Config, error) {
	var cfg reviewflow.Config
	if strings.TrimSpace(wf.ConfigJSON) != "" {
		if err := json.Unmarshal([]byte(wf.ConfigJSON), &cfg); err != nil {
			return cfg, fmt.Errorf("workflow 配置 JSON 非法: %w", err)
		}
	}
	cfg.SchemaVersion = wf.SchemaVersion
	cfg.Slug = wf.Slug
	cfg.Name = wf.Name
	cfg.Description = wf.Description
	return cfg, nil
}

// applyReviewWorkflowConfig 配置 → 存储行（工作副本）。
func applyReviewWorkflowConfig(wf *storage.ReviewWorkflow, cfg reviewflow.Config) {
	raw, _ := json.Marshal(cfg)
	wf.Slug = cfg.Slug
	wf.Name = cfg.Name
	wf.Description = cfg.Description
	wf.SchemaVersion = cfg.SchemaVersion
	wf.ConfigJSON = string(raw)
}

// reviewWorkflowStorageFromConfig 配置 → 新建草稿行。
func reviewWorkflowStorageFromConfig(cfg reviewflow.Config, actor string) *storage.ReviewWorkflow {
	wf := storage.NewReviewWorkflow(actor)
	applyReviewWorkflowConfig(wf, cfg)
	return wf
}

// reviewWorkflowUpdateFromConfig 配置 → 整字段更新载荷。
func reviewWorkflowUpdateFromConfig(cfg reviewflow.Config, dirty bool, actor string) storage.ReviewWorkflowUpdate {
	raw, _ := json.Marshal(cfg)
	return storage.ReviewWorkflowUpdate{
		Name:          cfg.Name,
		Description:   cfg.Description,
		SchemaVersion: cfg.SchemaVersion,
		ConfigJSON:    string(raw),
		Dirty:         dirty,
		UpdatedBy:     actor,
	}
}

func toIDLReviewWorkflow(wf *storage.ReviewWorkflow) *argus.ReviewWorkflow {
	return &argus.ReviewWorkflow{
		ID:             wf.ID,
		Slug:           wf.Slug,
		Name:           wf.Name,
		Description:    strPtr(wf.Description),
		Status:         wf.Status,
		SchemaVersion:  wf.SchemaVersion,
		CurrentVersion: int32(wf.CurrentVersion),
		Dirty:          wf.Dirty,
		ConfigJSON:     strPtr(wf.ConfigJSON),
		CreatedBy:      strPtr(wf.CreatedBy),
		UpdatedBy:      strPtr(wf.UpdatedBy),
		CreatedAt:      i64Ptr(wf.CreatedAt.Unix()),
		UpdatedAt:      i64Ptr(wf.UpdatedAt.Unix()),
	}
}

func toIDLReviewWorkflowVersion(v *storage.ReviewWorkflowVersion) *argus.ReviewWorkflowVersion {
	return &argus.ReviewWorkflowVersion{
		ID:         v.ID,
		WorkflowID: v.WorkflowID,
		Version:    int32(v.Version),
		Note:       strPtr(v.Note),
		ConfigJSON: strPtr(v.ConfigJSON),
		CreatedBy:  strPtr(v.CreatedBy),
		CreatedAt:  i64Ptr(v.CreatedAt.Unix()),
	}
}

func toIDLReviewWorkflowBinding(b *storage.ReviewWorkflowBinding) *argus.ReviewWorkflowBinding {
	return &argus.ReviewWorkflowBinding{
		ID:         b.ID,
		WorkflowID: b.WorkflowID,
		Platform:   b.Platform,
		Owner:      b.Owner,
		Repo:       b.Repo,
		Enabled:    b.Enabled,
		Priority:   int32(b.Priority),
		CreatedBy:  strPtr(b.CreatedBy),
		CreatedAt:  i64Ptr(b.CreatedAt.Unix()),
	}
}
