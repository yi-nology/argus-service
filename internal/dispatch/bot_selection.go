// bot_selection.go —— V12-b ReviewBot 运行时选择：把已装配插件包装成
// bot:<slug> 执行体（manifest 归属 + instructions 注入 + advisory 标记）。
//
// 边界：dispatch 不依赖 storage；runner 把 storage.ReviewBot 转成 BotSpec 后
// 调用本文件。信任锚点（harness 已装配/启用）在此 fail-closed 再校验一次。

package dispatch

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/yi-nology/argus/internal/plugin"
)

// BotSpec runner 侧传入的 Bot 运行参数。
type BotSpec struct {
	Slug         string
	Version      int
	Instructions string
	GateMode     string
	Advisory     bool
}

// BotSelection 用已装配插件合成 bot:<slug> 选择。
//
// 生效判定与 native 选择面同源（Dispatcher.harnessEnabled）：yaml 停用但
// /agents 覆盖启用的 harness 可用；Unavailable 恒不可救活（fail-closed）。
func (d *Dispatcher) BotSelection(ctx context.Context, harness string, spec BotSpec) (Selection, error) {
	if d == nil || d.reg == nil {
		return Selection{}, fmt.Errorf("bot: 插件登记簿未装配")
	}
	slug := strings.TrimSpace(spec.Slug)
	if slug == "" {
		return Selection{}, fmt.Errorf("bot: slug 为空")
	}
	reg, ok := d.reg.Get(strings.TrimSpace(harness))
	if !ok {
		return Selection{}, fmt.Errorf("bot: harness %q 未装配", harness)
	}
	if !d.harnessEnabled(ctx, reg) {
		return Selection{}, fmt.Errorf("bot: harness %q 不可用（停用或装配失败）", harness)
	}
	m := reg.Manifest
	m.Name = botName(slug)
	return Selection{
		Reg: &Registration{
			Manifest:  m,
			Plugin:    &botPlugin{inner: reg.Plugin, spec: spec},
			Enabled:   true,
			SkillRefs: reg.SkillRefs,
		},
		Reason: botName(slug),
	}, nil
}

func botName(slug string) string { return "bot:" + slug }

type botPlugin struct {
	inner plugin.AgentPlugin
	spec  BotSpec
}

func (p *botPlugin) Manifest() plugin.AgentManifest {
	m := p.inner.Manifest()
	m.Name = botName(p.spec.Slug)
	return m
}

func (p *botPlugin) Invoke(ctx context.Context, task plugin.Task) (plugin.Result, error) {
	if task.Artifacts == nil {
		task.Artifacts = map[string]string{}
	}
	if in := strings.TrimSpace(p.spec.Instructions); in != "" {
		task.Artifacts[plugin.ArtifactBotInstructions] = in
	}
	task.Artifacts[plugin.ArtifactBotSlug] = p.spec.Slug
	task.Artifacts[plugin.ArtifactBotVersion] = strconv.Itoa(p.spec.Version)
	if p.spec.GateMode != "" {
		task.Artifacts[plugin.ArtifactBotGateMode] = p.spec.GateMode
	}
	res, err := p.inner.Invoke(ctx, task)
	for i := range res.Findings {
		res.Findings[i].By = botName(p.spec.Slug)
		if p.spec.Advisory {
			res.Findings[i].Advisory = true
		}
	}
	return res, err
}

var _ plugin.AgentPlugin = (*botPlugin)(nil)
