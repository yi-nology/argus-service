package reviewflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	slugRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)
	stepIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
)

// ParseConfig 严格解析配置 JSON：单对象、未知字段拒绝、字节上限、尾随内容拒绝。
func ParseConfig(data []byte) (Config, error) {
	var cfg Config
	if len(bytes.TrimSpace(data)) == 0 {
		return cfg, fmt.Errorf("workflow: 配置为空")
	}
	if len(data) > MaxConfigBytes {
		return cfg, fmt.Errorf("workflow: 配置超过 %d 字节上限", MaxConfigBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("workflow: 配置解析失败: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return cfg, fmt.Errorf("workflow: 配置尾部存在多余内容")
	}
	return cfg, nil
}

func (c Config) validateHeader() error {
	if strings.TrimSpace(c.SchemaVersion) != SchemaV1 {
		return fmt.Errorf("workflow: schema_version 必须为 %q", SchemaV1)
	}
	if !slugRe.MatchString(strings.TrimSpace(c.Slug)) {
		return fmt.Errorf("workflow: slug 非法（需匹配 %s）", slugRe.String())
	}
	name := strings.TrimSpace(c.Name)
	if name == "" {
		return fmt.Errorf("workflow: name 不能为空")
	}
	if utf8.RuneCountInString(name) > MaxNameBytes {
		return fmt.Errorf("workflow: name 超过 %d 字符", MaxNameBytes)
	}
	if utf8.RuneCountInString(c.Description) > MaxDescriptionBytes {
		return fmt.Errorf("workflow: description 超过 %d 字符", MaxDescriptionBytes)
	}
	if len(c.Steps) == 0 {
		return fmt.Errorf("workflow: steps 不能为空")
	}
	if len(c.Steps) > MaxSteps {
		return fmt.Errorf("workflow: steps 超过 %d 步上限", MaxSteps)
	}
	if c.Limits.MaxParallel < 0 || c.Limits.MaxParallel > MaxParallel {
		return fmt.Errorf("workflow: limits.max_parallel 必须在 [1,%d]（0=缺省 %d）", MaxParallel, DefaultMaxParallel)
	}
	if t := c.Limits.MaxTokensPerStep; t != 0 && (t < MinTokensPerStep || t > MaxTokensPerStep) {
		return fmt.Errorf("workflow: limits.max_tokens_per_step 必须在 [%d,%d]（0=不限制）", MinTokensPerStep, MaxTokensPerStep)
	}
	return nil
}

func validateStepDependencies(s Step, ids map[string]Step) error {
	seen := make(map[string]bool, len(s.Needs))
	for _, dep := range s.Needs {
		if dep == s.ID {
			return fmt.Errorf("workflow: step %q 不能依赖自身", s.ID)
		}
		if _, ok := ids[dep]; !ok {
			return fmt.Errorf("workflow: step %q 依赖不存在的 step %q", s.ID, dep)
		}
		if seen[dep] {
			return fmt.Errorf("workflow: step %q needs 重复 %q", s.ID, dep)
		}
		seen[dep] = true
	}
	if s.EffectiveMode() == ModeCrossReview {
		for _, src := range s.InputFrom {
			if _, ok := ids[src]; !ok {
				return fmt.Errorf("workflow: step %q input_from 引用不存在的 step %q", s.ID, src)
			}
			if !slices.Contains(s.Needs, src) {
				return fmt.Errorf("workflow: step %q input_from %q 必须是 needs 的子集", s.ID, src)
			}
		}
	}
	return nil
}

// Validate 纯配置校验（不查 Bot 是否存在/发布——那属于 service 信任锚）。
func (c Config) Validate() error {
	if err := c.validateHeader(); err != nil {
		return err
	}
	ids := make(map[string]Step, len(c.Steps))
	for i := range c.Steps {
		s := c.Steps[i]
		if err := s.validate(); err != nil {
			return fmt.Errorf("workflow: steps[%d]: %w", i, err)
		}
		if _, dup := ids[s.ID]; dup {
			return fmt.Errorf("workflow: step id %q 重复", s.ID)
		}
		ids[s.ID] = s
	}
	for i := range c.Steps {
		if err := validateStepDependencies(c.Steps[i], ids); err != nil {
			return err
		}
	}
	_, err := c.Layers()
	return err
}

func (s Step) validate() error {
	if !stepIDRe.MatchString(strings.TrimSpace(s.ID)) {
		return fmt.Errorf("id 非法（需匹配 %s）", stepIDRe.String())
	}
	if !slugRe.MatchString(strings.TrimSpace(s.Bot)) {
		return fmt.Errorf("bot slug 非法（需匹配 %s）", slugRe.String())
	}
	if s.BotVersion < 0 {
		return fmt.Errorf("bot_version 不能为负")
	}
	if m := strings.TrimSpace(s.Mode); m != "" && !IsValidMode(m) {
		return fmt.Errorf("mode 非法（词表 %v）", ModeKeys())
	}
	mode := s.EffectiveMode()
	if mode == ModeReview && len(s.InputFrom) > 0 {
		return fmt.Errorf("input_from 仅 cross_review 模式可用")
	}
	if mode == ModeCrossReview && len(s.InputFrom) == 0 {
		return fmt.Errorf("cross_review 模式必须声明 input_from")
	}
	if err := s.validateRoute(); err != nil {
		return err
	}
	return s.When.Validate()
}

// maxRouteCostUSD 路由成本上限合理上界（防明显手误：如把 $0.05 写成 5000）。
const maxRouteCostUSD = 1000.0

// validateRoute 校验 V15 候选与路由策略（向后兼容：无 candidates 时策略不得配置）。
func (s Step) validateRoute() error {
	if len(s.Candidates) > MaxCandidates {
		return fmt.Errorf("candidates 超过 %d 个", MaxCandidates)
	}
	if len(s.Candidates) == 0 {
		if s.RoutePolicy != nil {
			return fmt.Errorf("route_policy 仅允许配置 candidates 时使用")
		}
		return nil
	}
	seen := make(map[string]bool, len(s.Candidates))
	for i, c := range s.Candidates {
		c = strings.TrimSpace(c)
		if !slugRe.MatchString(c) {
			return fmt.Errorf("candidates[%d] bot slug 非法（需匹配 %s）", i, slugRe.String())
		}
		if seen[c] {
			return fmt.Errorf("candidates[%d] 重复：%q", i, c)
		}
		seen[c] = true
	}
	if botSlug := strings.TrimSpace(s.Bot); !seen[botSlug] {
		return fmt.Errorf("candidates 必须包含默认回落 bot %q（同时作为候选首位语义）", botSlug)
	}
	if s.RoutePolicy != nil {
		return s.RoutePolicy.validate()
	}
	return nil
}

// validate 路由策略数值/词表边界。
func (p RoutePolicy) validate() error {
	if r := strings.TrimSpace(p.RiskLevel); r != "" && !IsValidRisk(r) {
		return fmt.Errorf("route_policy.risk_level 非法（词表 %v）", RiskKeys())
	}
	if p.MaxCostUSD < 0 || p.MaxCostUSD > maxRouteCostUSD {
		return fmt.Errorf("route_policy.max_cost_usd 超界（0..%g）", maxRouteCostUSD)
	}
	if p.MinAccuracy < 0 || p.MinAccuracy > 1 {
		return fmt.Errorf("route_policy.min_accuracy 超界（0..1）")
	}
	if p.MinCases < 0 {
		return fmt.Errorf("route_policy.min_cases 不能为负")
	}
	if p.FeedbackWeight != nil && (*p.FeedbackWeight < 0 || *p.FeedbackWeight > 1) {
		return fmt.Errorf("route_policy.feedback_weight 超界（0..1）")
	}
	if p.Weights != nil {
		w := *p.Weights
		if w.Accuracy < 0 || w.FalsePositive < 0 || w.Cost < 0 || w.Latency < 0 {
			return fmt.Errorf("route_policy.weights 不能为负")
		}
		if w.sum() <= 0 {
			return fmt.Errorf("route_policy.weights 至少一项权重大于 0")
		}
	}
	return nil
}

// EffectiveCandidates 生效候选（V15）：candidates 为空回落 [bot]（既有单 Bot 行为）；
// 首位恒为默认回落 bot（无历史/全过滤时选中它），其余候选按配置顺序
// （同时也是同等分数时的确定性 tie-break 顺序）。
func (s Step) EffectiveCandidates() []string {
	bot := strings.TrimSpace(s.Bot)
	out := make([]string, 0, len(s.Candidates)+1)
	seen := make(map[string]bool, len(s.Candidates)+1)
	if bot != "" {
		out = append(out, bot)
		seen[bot] = true
	}
	for _, c := range s.Candidates {
		c = strings.TrimSpace(c)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

// Validate 条件校验（路径仓内相对 glob、事件词表、标签非空）。
func (w When) Validate() error {
	if m := strings.TrimSpace(w.Match); m != "" && !IsValidMatch(m) {
		return fmt.Errorf("when.match 非法（词表 %v）", MatchKeys())
	}
	if len(w.Paths) > MaxPaths {
		return fmt.Errorf("when.paths 超过 %d 条", MaxPaths)
	}
	if len(w.Labels) > MaxLabels {
		return fmt.Errorf("when.labels 超过 %d 条", MaxLabels)
	}
	if len(w.Events) > MaxEvents {
		return fmt.Errorf("when.events 超过 %d 条", MaxEvents)
	}
	for i, p := range w.Paths {
		p = strings.TrimSpace(p)
		if p == "" {
			return fmt.Errorf("when.paths[%d] 为空", i)
		}
		if len(p) > MaxTriggerValueBytes {
			return fmt.Errorf("when.paths[%d] 超过 %d 字节", i, MaxTriggerValueBytes)
		}
		if strings.ContainsAny(p, "\x00\r\n") {
			return fmt.Errorf("when.paths[%d] 含控制字符", i)
		}
		if strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
			return fmt.Errorf("when.paths[%d] 必须是仓内相对 glob", i)
		}
		for _, seg := range strings.Split(p, "/") {
			if seg == ".." {
				return fmt.Errorf("when.paths[%d] 不得包含上级目录段", i)
			}
		}
	}
	for i, l := range w.Labels {
		l = strings.TrimSpace(l)
		if l == "" {
			return fmt.Errorf("when.labels[%d] 为空", i)
		}
		if len(l) > MaxTriggerValueBytes {
			return fmt.Errorf("when.labels[%d] 超过 %d 字节", i, MaxTriggerValueBytes)
		}
		if strings.ContainsAny(l, "\x00\r\n") {
			return fmt.Errorf("when.labels[%d] 含控制字符", i)
		}
	}
	for i, e := range w.Events {
		if !IsValidEvent(strings.TrimSpace(e)) {
			return fmt.Errorf("when.events[%d] 非法（词表 %v）", i, EventKeys())
		}
	}
	if r := strings.TrimSpace(w.MinImpactRisk); r != "" && !IsValidRisk(r) {
		return fmt.Errorf("when.min_impact_risk 非法（词表 %v）", RiskKeys())
	}
	return nil
}

// Layers 拓扑分层（返回每层 step id，层内保持配置顺序）；有环返回错误。
func (c Config) Layers() ([][]string, error) {
	index := make(map[string]int, len(c.Steps))
	for i := range c.Steps {
		index[c.Steps[i].ID] = i
	}
	indeg := make([]int, len(c.Steps))
	next := make([][]int, len(c.Steps))
	for i := range c.Steps {
		for _, dep := range c.Steps[i].Needs {
			j, ok := index[dep]
			if !ok {
				return nil, fmt.Errorf("workflow: step %q 依赖不存在", dep)
			}
			next[j] = append(next[j], i)
			indeg[i]++
		}
	}
	var layers [][]string
	done := 0
	for done < len(c.Steps) {
		var layer []string
		var idxs []int
		for i := range c.Steps {
			if indeg[i] == 0 {
				layer = append(layer, c.Steps[i].ID)
				idxs = append(idxs, i)
			}
		}
		if len(layer) == 0 {
			return nil, fmt.Errorf("workflow: steps 存在环")
		}
		layers = append(layers, layer)
		for _, i := range idxs {
			indeg[i] = -1
			done++
			for _, nx := range next[i] {
				indeg[nx]--
			}
		}
	}
	return layers, nil
}

// Normalize 填充缺省值（原地）。
func (c *Config) Normalize() {
	c.Slug = strings.TrimSpace(c.Slug)
	c.Name = strings.TrimSpace(c.Name)
	c.Description = strings.TrimSpace(c.Description)
	for i := range c.Steps {
		s := &c.Steps[i]
		s.ID = strings.TrimSpace(s.ID)
		s.Bot = strings.TrimSpace(s.Bot)
		if m := strings.TrimSpace(s.Mode); m == "" {
			s.Mode = ModeReview
		} else {
			s.Mode = m // 非法值保留给 Validate 拒绝，不静默回落
		}
		// 条件组合模式：空 = all（保持存量 AND 语义）；显式值仅去空白——
		// 非法值必须保留给 Validate 拒绝（经 EffectiveMatch 会静默回落 all，
		// 使 ANY 写错时条件组合从 OR 变 AND 且校验永远看不到原值）。
		if m := strings.TrimSpace(s.When.Match); m == "" {
			s.When.Match = MatchAll
		} else {
			s.When.Match = m
		}
		for i := range s.Candidates {
			s.Candidates[i] = strings.TrimSpace(s.Candidates[i])
		}
		if s.RoutePolicy != nil {
			s.RoutePolicy.RiskLevel = strings.ToLower(strings.TrimSpace(s.RoutePolicy.RiskLevel))
		}
	}
	if c.Limits.MaxParallel == 0 {
		c.Limits.MaxParallel = DefaultMaxParallel
	}
}
