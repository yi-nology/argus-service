// mutex.go —— 技能互斥与 A/B 对比（#OCR 适配）。
//
// 背景：内置 correctness/security 与外部 CLI 复核器（alibaba/open-code-review）
// 会同时声明 skills:[code-review]——同技能多专家默认全跑，token 双花且意见
// 重复（Merger 只能事后指纹去重）。互斥组把「谁代表这个技能」变成显式声明：
//
//   - mutex: <group> + priority: N（AgentDecl）——同组互斥；
//   - mutexMode: exclusive（默认）每组只跑优胜者（priority 降序，同分名字典序；
//     lockRepoConfig 插件豁免压制——安全审查不可被互斥关掉）；
//   - mutexMode: ab 组内全跑，产出独有/共识计数对比（BuildABCompare）。
//
// 纯确定性：不走 LLM、不改指纹语义，与「裁决不走 LLM」铁律一致。
package dispatch

import (
	"fmt"
	"slices"
	"strings"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

// WithMutexMode 注入互斥组运行模式（plugin.MutexModeExclusive|MutexModeAB）。
// 空串按 exclusive 处理（收口优先的保守默认）。
func (d *Dispatcher) WithMutexMode(mode string) *Dispatcher {
	switch mode {
	case "", plugin.MutexModeExclusive, plugin.MutexModeAB:
		d.mutexMode = mode
	default:
		d.log.Warn("argus.dispatch.mutex_mode_invalid", "mode", mode,
			"hint", "词表 exclusive|ab；非法值按 exclusive 处理")
		d.mutexMode = plugin.MutexModeExclusive
	}
	return d
}

// MutexMode 当前生效模式（空 = exclusive）。
func (d *Dispatcher) MutexMode() string {
	if d.mutexMode == plugin.MutexModeAB {
		return plugin.MutexModeAB
	}
	return plugin.MutexModeExclusive
}

// ApplyMutex 技能互斥过滤：返回保留集与确定性注记。
//   - exclusive：每组保留优胜者（priority 降序 → 名字典序），余者让位；
//   - ab：全部保留（对比模式无让位，注记成团）。
//
// lockRepoConfig 插件豁免压制（红线 3：安全审查不可关）；组内 <2 成员即 no-op。
// 注册表里同组但未入选（仓库 use/disable 排除、停用、未触发）的成员也出注记
// ——A/B 对比面缺角必须可见，静默缺席会让人误读对比结论（合理性面）。
func (d *Dispatcher) ApplyMutex(sel []Selection) (keep []Selection, notes []string) {
	keep = make([]Selection, 0, len(sel))
	groups := map[string][]Selection{}
	for _, s := range sel {
		g := s.Reg.Manifest.Mutex
		if g == "" {
			keep = append(keep, s)
			continue
		}
		groups[g] = append(groups[g], s)
	}
	// 组名典序遍历：注记输出稳定（同输入必同输出）。
	names := mapsKeys(groups)
	slices.Sort(names)
	for _, g := range names {
		members := groups[g]
		// 注册表里同组未入选者（配置排除/停用/未触发）：对比面不完整注记。
		if missing := d.mutexGroupMissing(g, members); len(missing) > 0 {
			notes = append(notes, fmt.Sprintf(
				"技能互斥组 %s：%s 未入选（仓库配置排除/停用/未触发）——对比面不完整",
				g, strings.Join(missing, "、")))
		}
		if len(members) < 2 {
			keep = append(keep, members...)
			continue
		}
		members = sortMutexCandidates(members)
		if d.MutexMode() == plugin.MutexModeAB {
			keep = append(keep, members...)
			notes = append(notes, fmt.Sprintf("A/B 对比组 %s：%s 全跑对比",
				g, strings.Join(mutexMemberNames(members), " ∥ ")))
			continue
		}
		// exclusive：优胜者 = 列首（已按 priority 降序/名字典序排定）；
		// lockRepoConfig 成员豁免压制——即使不是列首也保留。
		winner := members[0]
		for _, m := range members {
			if m.Reg.LockRepoConfig {
				keep = append(keep, m)
				if m.Reg.Manifest.Name != winner.Reg.Manifest.Name {
					notes = append(notes, fmt.Sprintf(
						"技能互斥组 %s：%s 保留（lock 插件豁免压制）", g, m.Reg.Manifest.Name))
				}
				continue
			}
			if m.Reg.Manifest.Name == winner.Reg.Manifest.Name {
				keep = append(keep, m)
				continue
			}
			notes = append(notes, fmt.Sprintf(
				"技能互斥组 %s：%s 让位于 %s（priority %d < %d）",
				g, m.Reg.Manifest.Name, winner.Reg.Manifest.Name,
				m.Reg.Manifest.Priority, winner.Reg.Manifest.Priority))
		}
	}
	return keep, notes
}

// mutexGroupMissing 注册表里同组但不在本轮入选集的成员名（字典序）。
func (d *Dispatcher) mutexGroupMissing(group string, selected []Selection) []string {
	inSel := map[string]bool{}
	for _, s := range selected {
		inSel[s.Reg.Manifest.Name] = true
	}
	var missing []string
	for _, reg := range d.reg.Snapshot() {
		if reg.Manifest.Mutex != group || inSel[reg.Manifest.Name] {
			continue
		}
		missing = append(missing, reg.Manifest.Name)
	}
	slices.Sort(missing)
	return missing
}

// sortMutexCandidates 组内稳定裁决序：priority 降序 → 名字典序。
func sortMutexCandidates(members []Selection) []Selection {
	out := append([]Selection(nil), members...)
	slices.SortStableFunc(out, func(a, b Selection) int {
		pa, pb := a.Reg.Manifest.Priority, b.Reg.Manifest.Priority
		if pa != pb {
			return pb - pa // 降序
		}
		return strings.Compare(a.Reg.Manifest.Name, b.Reg.Manifest.Name)
	})
	return out
}

// BuildABCompare 按互斥组聚合 A/B 对比（mutexMode=ab 且组内 ≥2 实跑才有意义）。
// 归因读 finding.By（合并后多来源会拼接 "a,b"）：仅组内成员计入。
func BuildABCompare(findings []domain.Finding, sel []Selection) *plugin.ABCompareReport {
	groups := map[string][]string{}
	for _, s := range sel {
		if g := s.Reg.Manifest.Mutex; g != "" {
			groups[g] = append(groups[g], s.Reg.Manifest.Name)
		}
	}
	var rep *plugin.ABCompareReport
	groupNames := mapsKeys(groups)
	slices.Sort(groupNames)
	for _, g := range groupNames {
		members := groups[g]
		slices.Sort(members)
		if len(members) < 2 {
			continue
		}
		cmp := plugin.ABGroupCompare{
			Group:     g,
			Members:   members,
			Exclusive: map[string]int{},
		}
		memberSet := map[string]bool{}
		for _, m := range members {
			memberSet[m] = true
		}
		for i := range findings {
			hit := map[string]bool{}
			for _, by := range strings.Split(findings[i].By, ",") {
				by = strings.TrimSpace(by)
				if memberSet[by] {
					hit[by] = true
				}
			}
			if len(hit) == 0 {
				continue
			}
			cmp.Total++
			if len(hit) == 1 {
				for m := range hit {
					cmp.Exclusive[m]++
				}
				continue
			}
			cmp.Shared++
		}
		if rep == nil {
			rep = &plugin.ABCompareReport{}
		}
		rep.Groups = append(rep.Groups, cmp)
	}
	return rep
}

// mutexMemberNames 成员名列表（注记渲染用，保持传入序）。
func mutexMemberNames(members []Selection) []string {
	out := make([]string, 0, len(members))
	for _, m := range members {
		out = append(out, m.Reg.Manifest.Name)
	}
	return out
}

// mapsKeys map 键升序快照（Go 泛型小件；避免每个调用点 import maps）。
func mapsKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
