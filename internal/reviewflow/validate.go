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
	return s.When.Validate()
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
		// 条件组合模式显式化（空 = all，保持存量 AND 语义）。
		s.When.Match = s.When.EffectiveMatch()
	}
	if c.Limits.MaxParallel == 0 {
		c.Limits.MaxParallel = DefaultMaxParallel
	}
}
