// dispatcher_selector.go —— 插件选择器（selector）：从 dispatcher.go 机械拆出
//（v9.4.0 超长文件回阈值；同包零 API 变化，语义/注释原样搬移）。

package dispatch

import (
	"context"
	"fmt"

	"github.com/yi-nology/argus/internal/plugin"
)

type selector struct {
	d            *Dispatcher
	pr           *plugin.PRContext
	changedFiles []string
	skills       []string
	rc           *plugin.RepoConfig
	out          []Selection
	seen         map[string]bool
	consensus    map[string]bool // consensus 编队成员不进 fan-out（v3.4 语义）
	useSet       map[string]bool
	disableSet   map[string]bool
	// overrides 覆盖层快照（v9.4.0）：Select 期由 provider 读一次（nil = 无覆盖层）。
	overrides map[string]bool
}

func (d *Dispatcher) newSelector(ctx context.Context, pr *plugin.PRContext, changedFiles, skills []string, rc *plugin.RepoConfig) *selector {
	s := &selector{d: d, pr: pr, changedFiles: changedFiles, skills: skills, rc: rc,
		seen: map[string]bool{}, consensus: map[string]bool{},
		useSet: map[string]bool{}, disableSet: map[string]bool{},
		overrides: map[string]bool{}}
	// 覆盖层快照读一次（每次审查一条索引级查询）；provider 侧负责读失败降级。
	if d.overridesProvider != nil {
		if m := d.overridesProvider(ctx); m != nil {
			s.overrides = m
		}
	}
	if rc != nil {
		for _, n := range rc.Use {
			s.useSet[n] = true
		}
		for _, n := range rc.Disable {
			s.disableSet[n] = true
		}
	}
	return s
}

// effectiveEnabled 生效值（v9.4.0 覆盖层）：unavailablePlugin 恒 false（运行期
// 必报错，覆盖救不活——fail-closed）；可用插件覆盖行一旦写入即**完全接管**生效值
// （含开「yaml 显式停用但可用」的插件，v9.4.0 拍板语义），无覆盖行回装配值。
func (s *selector) effectiveEnabled(reg *Registration) bool {
	if reg.Unavailable {
		return false
	}
	if v, ok := s.overrides[reg.Manifest.Name]; ok {
		return v
	}
	return reg.Enabled
}

// SelectionEnv 一次任务解析期的覆盖层只读快照：Runner 解析 N 个绑定 Bot 时
// 只读一次 plugin_overrides（O(N) → O(1)），且同任务内所有选择看到一致生效值。
// 零值 = 无覆盖层快照（按装配值）；用 NewSelectionEnv 从 ctx 读取。
type SelectionEnv struct {
	overrides map[string]bool
}

// NewSelectionEnv 读取一次覆盖层（provider nil = 无覆盖层）。
func (d *Dispatcher) NewSelectionEnv(ctx context.Context) SelectionEnv {
	env := SelectionEnv{overrides: map[string]bool{}}
	if d != nil && d.overridesProvider != nil {
		if m := d.overridesProvider(ctx); m != nil {
			env.overrides = m
		}
	}
	return env
}

// effectiveEnabled 与 selector.effectiveEnabled 同语义。
func (e SelectionEnv) effectiveEnabled(reg *Registration) bool {
	if reg == nil || reg.Unavailable {
		return false
	}
	if v, ok := e.overrides[reg.Manifest.Name]; ok {
		return v
	}
	return reg.Enabled
}

func (d *Dispatcher) harnessEnabledEnv(env SelectionEnv, reg *Registration) bool {
	return env.effectiveEnabled(reg)
}

// add 入选门：enabled × consensus 排除 × skills 交集 × 去重（保留首个原因）。
func (s *selector) add(reg *Registration, reason string) {
	if !s.effectiveEnabled(reg) {
		return
	}
	if s.consensus[reg.Manifest.Name] {
		return
	}
	if !plugin.ListOverlap(reg.Manifest.Skills, s.skills) {
		return
	}
	if s.seen[reg.Manifest.Name] { // 保留首个原因
		return
	}
	s.seen[reg.Manifest.Name] = true
	s.out = append(s.out, Selection{Reg: reg, Reason: reason})
}

// base 基础通道：Triggers 命中的注册插件（lock 无视仓库配置；use 白名单/disable
// 黑名单只约束普通插件）。
func (s *selector) base() {
	for _, reg := range s.d.reg.Snapshot() {
		if !s.effectiveEnabled(reg) {
			continue
		}
		if !plugin.ListOverlap(reg.Manifest.Skills, s.skills) {
			continue
		}
		triggered := reg.Manifest.Triggers.Empty() ||
			reg.Manifest.Triggers.Match(s.changedFiles, s.pr.Labels, s.pr.EventType)
		if !triggered {
			continue
		}
		if reg.LockRepoConfig {
			s.add(reg, "lock")
			continue
		}
		if s.disableSet[reg.Manifest.Name] {
			continue
		}
		if len(s.useSet) > 0 && !s.useSet[reg.Manifest.Name] {
			continue
		}
		s.add(reg, "base")
	}
}

// routing 通道：仓库 routing 规则命中（paths/labels）追加其 use 引用的插件
// （routing 只引用已注册插件名——解析期已校验）。
func (s *selector) routing() {
	if s.rc == nil {
		return
	}
	for i, rule := range s.rc.Routing {
		if !plugin.MatchAnyGlob(rule.Paths, s.changedFiles) && !plugin.ListOverlap(rule.Labels, s.pr.Labels) {
			continue
		}
		for _, n := range rule.Use {
			reg, ok := s.d.reg.Get(n)
			if !ok {
				continue
			}
			if reg.LockRepoConfig {
				s.add(reg, "lock")
				continue
			}
			if s.disableSet[n] {
				continue
			}
			s.add(reg, fmt.Sprintf("routing[%d]", i))
		}
	}
}

// squads 通道：交叉审查编队追加（v3.3）。skills 词表不做限制——编队是"额外专家"，
// 不受仓库 use/disable 白名单约束，但插件必须在注册表且启用中；已在表中的不重复。
// v3.4：consensus 模式编队成员不进 fan-out——他们走 RunConsensus 黑板互看
// （workflow 在 fan-out 后单独召集），盲审并发对它们反而是错误语义。
func (s *selector) squads() {
	for _, sq := range s.d.squads {
		if sq.Mode == plugin.SquadModeConsensus {
			continue
		}
		if !squadTriggered(sq, s.changedFiles, s.pr.Labels) {
			continue
		}
		for _, n := range sq.Members {
			reg, ok := s.d.reg.Get(n)
			if !ok || !s.effectiveEnabled(reg) || s.seen[n] {
				continue
			}
			s.seen[n] = true
			s.out = append(s.out, Selection{Reg: reg, Reason: "squad:" + sq.Name})
		}
	}
}
