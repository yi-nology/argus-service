// service_impl_agents.go —— Service 方法体的包级实现（转发壳见原文件）。

package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

// stageDoneJSONKey stage 完成标志的 JSON 键（word_tables distinct 域：JSON
// 协议键与任务状态同形不同义，另起名字）。
const stageDoneJSONKey = "done"

// listAgents 的包级实现（转发壳见原文件）。
func listAgents(s *Service, ctx context.Context, platform, owner, repo string) *argus.ListAgentsResponse {
	resp := &argus.ListAgentsResponse{}
	// 覆盖层快照（v9.4.0）：enabled 字段=生效值（装配 ∧ 覆盖），override 字段回显
	// 覆盖行原值；读失败降级空表 + 告警（与 dispatch provider 同款 fail-open，
	// 观测面不为覆盖层读失败 5xx）。
	overrides := map[string]bool{}
	if m, err := s.Store.GetPluginOverrides(ctx); err != nil {
		s.log().Warn("argus.agents.overrides_read_failed", "error", err.Error())
	} else {
		overrides = m
	}
	for _, reg := range s.Registry.Snapshot() {
		m := reg.Manifest
		// 生效值（v9.4.0 覆盖层拍板语义，与 dispatch 门同源）：unavailable 恒
		// false；可用插件覆盖行接管（含开「yaml 停用但可用」），无覆盖行回装配值。
		effective := effectiveAgentEnabled(reg, overrides)
		dto := &argus.AgentManifestDTO{
			Name:          m.Name,
			Kind:          kindToIDL(m.Kind),
			Skills:        m.Skills,
			Enabled:       effective,
			Needs:         m.Needs.Strings(),
			TriggerPaths:  m.Triggers.Paths,
			TriggerLabels: m.Triggers.Labels,
		}
		// 技能互斥可观测（#OCR 适配）：组名/优先级透出，选型裁决可复算。
		if m.Mutex != "" {
			dto.Mutex = strPtr(m.Mutex)
			p := int32(m.Priority)
			dto.MutexPriority = &p
		}
		if v, ok := overrides[m.Name]; ok {
			dto.Override = &v
		}
		if reg.Unavailable {
			dto.UnavailableReason = strPtr(reg.UnavailableReason)
		}
		if m.Cost != "" {
			dto.Cost = strPtr(m.Cost)
		}
		if m.Timeout > 0 {
			ms := m.Timeout.Milliseconds()
			dto.TimeoutMs = &ms
		}
		if m.Version != "" {
			dto.Version = strPtr(m.Version)
		}
		if m.Protocol != "" {
			p := protocolToIDL(m.Protocol)
			dto.Protocol = &p
		}
		resp.Agents = append(resp.Agents, dto)
	}

	if platform != "" && owner != "" && repo != "" {
		resp.RepoConfig = s.repoConfigView(ctx, platform, owner, repo)
	}
	return resp
}

// repoConfigView 的包级实现（转发壳见原文件）。
func repoConfigView(s *Service, ctx context.Context, platform, owner, repo string) *argus.RepoConfigView {
	view := &argus.RepoConfigView{Loaded: false}
	addWarn := func(msg string) {
		view.Warnings = append(view.Warnings, msg)
	}
	// 该查询参数路径实际读取目标仓库 .reviewagents.yaml——必须过仓库授权，
	// 否则带仓库约束 token 可读域外仓库配置（#301）。
	if !s.Authorize(ctx, platform, owner, repo) {
		authzDeniedMetric(ctx, "/agents")
		addWarn(ErrAuthzDenied.Error())
		return view
	}
	platform, _, ok := s.requirePlatform(platform)
	if !ok {
		addWarn("平台未接入: " + platform)
		return view
	}
	rc, err := s.SDK.LoadRepoConfigAuto(ctx, platform, owner, repo, "")
	if err != nil {
		addWarn("读取 .reviewagents.yaml 失败: " + err.Error())
		return view
	}
	view.Loaded = rc.Loaded
	statuses, warnings := dispatch.ObserveRepoConfig(s.Registry, rc)
	dispatch.SortStatuses(statuses)
	view.Use = rc.Use
	view.Disable = rc.Disable
	for _, rule := range rc.Routing {
		view.Routing = append(view.Routing, &argus.RoutingRuleView{
			Paths: rule.Paths, Labels: rule.Labels, Use: rule.Use,
		})
	}
	view.Warnings = append(view.Warnings, warnings...)
	for _, st := range statuses {
		item := &argus.RepoAgentStatus{
			Name:       st.Name,
			RepoEffect: st.Effect,
			Note:       strPtrOrEmpty(st.Note),
		}
		if len(st.RoutedBy) > 0 {
			ids := make([]string, 0, len(st.RoutedBy))
			for _, i := range st.RoutedBy {
				ids = append(ids, fmt.Sprintf("%d", i))
			}
			item.RoutedBy = strPtr(strings.Join(ids, ","))
		}
		view.Plugins = append(view.Plugins, item)
	}
	return view
}

// taskStages 的包级实现（转发壳见原文件）。
func taskStages(s *Service, ctx context.Context, taskID string) (map[string]any, bool) {
	task, err := s.Store.GetTask(ctx, taskID)
	if err != nil {
		return nil, false
	}
	if !s.taskVisible(ctx, task.Platform, task.Owner, task.Repo) {
		return nil, false // 域外任务按不存在处理（不泄露存在性）
	}
	stageDone := deriveStageDone(
		storage.DecodeJSONMap(task.StageArtifacts),
		storage.DecodeJSONMap(task.DebugJSON),
		task.ResultJSON, task.Verdict, task.Status)
	stages := make([]map[string]any, 0, len(plugin.StageTimeline))
	for _, st := range plugin.StageTimeline {
		stages = append(stages, map[string]any{"stage": st, stageDoneJSONKey: stageDone[st]})
	}
	return map[string]any{
		"task_id": task.ID, "status": task.Status, "verdict": task.Verdict,
		"stages": stages,
		// 任务级 trace 根（D2）：跨重试稳定，排障时拿它串整次审查的全部日志。
		"trace_id": task.TraceID,
		// 评测模式（G6）：控制台要能区分「这是真回帖了」还是「只分析没发」。
		"dry_run": task.DryRun,
	}, true
}

// findings 的包级实现（转发壳见原文件）。
func findings(s *Service, ctx context.Context, taskID string) ([]map[string]any, bool) {
	task, err := s.Store.GetTask(ctx, taskID)
	if err != nil {
		return nil, false
	}
	if !s.taskVisible(ctx, task.Platform, task.Owner, task.Repo) {
		return nil, false // 域外任务按不存在处理
	}
	findings, ok := taskFindings(task.ResultJSON)
	if !ok {
		return nil, false
	}
	out := make([]map[string]any, 0, len(findings))
	for _, f := range findings {
		out = append(out, findingDTO(f))
	}
	return out, true
}

// searchCode 的包级实现（转发壳见原文件）。
func searchCode(s *Service, ctx context.Context, platform, owner, repo, number, pattern, glob string, ignoreCase bool) (string, error) {
	if !s.repoAllowedFor(ctx, platform, owner, repo) {
		return "", errors.New(errRepoDenied)
	}
	return s.qa().SearchCode(ctx, platform, owner, repo, number, pattern, glob, ignoreCase)
}

// suggestion 的包级实现（转发壳见原文件）。
func suggestion(s *Service, ctx context.Context, taskID, fpPrefix string) (map[string]any, bool) {
	findings, ok := s.Findings(ctx, taskID)
	if !ok {
		return nil, false
	}
	for _, f := range findings {
		fp, _ := f["fp"].(string)
		if fp != "" && strings.HasPrefix(fp, fpPrefix) {
			return f, true
		}
	}
	return nil, false
}
