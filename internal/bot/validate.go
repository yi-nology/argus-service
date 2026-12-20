package bot

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	slugRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)
	modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
)

func (c Config) validateIdentity() error {
	if strings.TrimSpace(c.SchemaVersion) != SchemaV1 {
		return fmt.Errorf("bot: schema_version 必须为 %q（得到 %q）", SchemaV1, c.SchemaVersion)
	}
	if !slugRe.MatchString(strings.TrimSpace(c.Slug)) {
		return fmt.Errorf("bot: slug 非法（需匹配 %s）", slugRe.String())
	}
	name := strings.TrimSpace(c.Name)
	if name == "" {
		return fmt.Errorf("bot: name 不能为空")
	}
	if utf8.RuneCountInString(name) > MaxNameBytes {
		return fmt.Errorf("bot: name 超过 %d 字符", MaxNameBytes)
	}
	if utf8.RuneCountInString(c.Description) > MaxDescriptionBytes {
		return fmt.Errorf("bot: description 超过 %d 字符", MaxDescriptionBytes)
	}
	if !IsValidRole(strings.TrimSpace(c.Role)) {
		return fmt.Errorf("bot: role 非法（词表 %v）", RoleKeys())
	}
	return nil
}

func (c Config) validateRuntime() error {
	harness := strings.TrimSpace(c.Harness)
	if harness == "" {
		return fmt.Errorf("bot: harness 不能为空")
	}
	if len(harness) > MaxHarnessBytes {
		return fmt.Errorf("bot: harness 超过 %d 字节", MaxHarnessBytes)
	}
	if m := strings.TrimSpace(c.ExecutionMode); m != "" && !IsValidExecutionMode(m) {
		return fmt.Errorf("bot: execution_mode 非法（词表 %v）", ExecutionModeKeys())
	}
	if g := strings.TrimSpace(c.GateMode); g != "" && !IsValidGateMode(g) {
		return fmt.Errorf("bot: gate_mode 非法（词表 %v）", GateModeKeys())
	}
	if len(c.Instructions) > MaxInstructionsBytes {
		return fmt.Errorf("bot: instructions 超过 %d 字节", MaxInstructionsBytes)
	}
	if c.EffectiveGateMode() == GateBlocking && strings.TrimSpace(c.Instructions) == "" {
		return fmt.Errorf("bot: gate_mode=blocking 时 instructions 不能为空")
	}
	if model := strings.TrimSpace(c.Model); model != "" {
		if !modelRe.MatchString(model) || strings.Contains(model, "..") {
			return fmt.Errorf("bot: model 非法（需匹配 %s 且不含 ..）", modelRe.String())
		}
	}
	if p := strings.TrimSpace(c.HarnessProfile); p != "" && !slugRe.MatchString(p) {
		return fmt.Errorf("bot: harness_profile 非法（需为 profile slug：%s）", slugRe.String())
	}
	return nil
}

// Validate 纯规则校验（不查 harness 是否存在/启用——那属于 service 的信任
// 锚点校验）。空的可选档位合法（取默认值）；非法值一律拒绝。
func (c Config) Validate() error {
	if err := c.validateIdentity(); err != nil {
		return err
	}
	if err := c.validateRuntime(); err != nil {
		return err
	}
	for _, check := range []func() error{
		func() error { return validateSkillRefs(c.SkillRefs) },
		c.Triggers.Validate,
		c.Execution.Validate,
		c.EngineParams.Validate,
	} {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func validateSkillRefs(refs []string) error {
	if len(refs) > MaxSkillRefs {
		return fmt.Errorf("bot: skill_refs 超过 %d 条", MaxSkillRefs)
	}
	seen := make(map[string]bool, len(refs))
	for i, ref := range refs {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return fmt.Errorf("bot: skill_refs[%d] 为空", i)
		}
		if len(ref) > MaxHarnessBytes {
			return fmt.Errorf("bot: skill_refs[%d] 超过 %d 字节", i, MaxHarnessBytes)
		}
		if strings.ContainsAny(ref, "\x00\r\n") {
			return fmt.Errorf("bot: skill_refs[%d] 含控制字符", i)
		}
		if seen[ref] {
			return fmt.Errorf("bot: skill_refs 重复 %q", ref)
		}
		seen[ref] = true
	}
	return nil
}

// Validate 触发器校验：各维上限、值非空/无控制字符、路径必须是仓内相对 glob。
func (t Triggers) Validate() error {
	if m := strings.TrimSpace(t.Match); m != "" && !IsValidMatch(m) {
		return fmt.Errorf("bot: triggers.match 非法（词表 %v）", MatchKeys())
	}
	if len(t.Paths) > MaxTriggerPaths {
		return fmt.Errorf("bot: triggers.paths 超过 %d 条", MaxTriggerPaths)
	}
	if len(t.Labels) > MaxTriggerLabels {
		return fmt.Errorf("bot: triggers.labels 超过 %d 条", MaxTriggerLabels)
	}
	if len(t.Events) > MaxTriggerEvents {
		return fmt.Errorf("bot: triggers.events 超过 %d 条", MaxTriggerEvents)
	}
	for i, p := range t.Paths {
		if err := validateTriggerPath(p); err != nil {
			return fmt.Errorf("bot: triggers.paths[%d]: %w", i, err)
		}
	}
	for i, label := range t.Labels {
		if err := validateTriggerValue("labels", label); err != nil {
			return fmt.Errorf("bot: triggers.labels[%d]: %w", i, err)
		}
	}
	for i, event := range t.Events {
		event = strings.TrimSpace(event)
		if !IsValidEvent(event) {
			return fmt.Errorf("bot: triggers.events[%d] 非法（词表 %v）", i, EventKeys())
		}
	}
	return nil
}

func validateTriggerPath(p string) error {
	p = strings.TrimSpace(p)
	if err := validateTriggerValue("paths", p); err != nil {
		return err
	}
	if strings.HasPrefix(p, "/") {
		return fmt.Errorf("路径必须是仓内相对路径（不得以 / 开头）")
	}
	if strings.Contains(p, "\\") {
		return fmt.Errorf("路径不得使用反斜杠")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return fmt.Errorf("路径不得包含上级目录段")
		}
	}
	return nil
}

func validateTriggerValue(kind, v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return fmt.Errorf("%s 值不能为空", kind)
	}
	if len(v) > MaxTriggerValueBytes {
		return fmt.Errorf("%s 值超过 %d 字节", kind, MaxTriggerValueBytes)
	}
	if strings.ContainsAny(v, "\x00\r\n") {
		return fmt.Errorf("%s 值含控制字符", kind)
	}
	return nil
}

// Validate 执行画像校验（零值合法 = 取默认）。
func (e Execution) Validate() error {
	if e.TimeoutSeconds != 0 && (e.TimeoutSeconds < MinTimeoutSeconds || e.TimeoutSeconds > MaxTimeoutSeconds) {
		return fmt.Errorf("bot: execution.timeout_seconds 必须在 [%d,%d]", MinTimeoutSeconds, MaxTimeoutSeconds)
	}
	if s := strings.TrimSpace(e.Sandbox); s != "" && !IsValidSandbox(s) {
		return fmt.Errorf("bot: execution.sandbox 非法（词表 %v）", SandboxKeys())
	}
	if e.MaxReviewN != 0 && (e.MaxReviewN < 1 || e.MaxReviewN > MaxReviewN) {
		return fmt.Errorf("bot: execution.max_review_n 必须在 [1,%d]", MaxReviewN)
	}
	return nil
}

// Validate 专职引擎参数校验（nil/零值合法 = 不注入；白名单两项，未知语义拒）。
func (p *EngineParams) Validate() error {
	if p == nil {
		return nil
	}
	if e := strings.TrimSpace(p.Effort); e != "" && !IsValidEffort(e) {
		return fmt.Errorf("bot: engine_params.effort 非法（词表 %v）", EffortKeys())
	}
	if p.Rules == nil {
		return nil
	}
	if raw, err := json.Marshal(p.Rules); err != nil {
		return fmt.Errorf("bot: engine_params.rules 不可序列化: %w", err)
	} else if len(raw) > MaxEngineParamsByte {
		return fmt.Errorf("bot: engine_params.rules 超过 %d 字节上限", MaxEngineParamsByte)
	}
	globs := p.Rules.Include
	if len(globs) > MaxEngineGlobs {
		return fmt.Errorf("bot: engine_params.rules.include 超过 %d 条", MaxEngineGlobs)
	}
	if len(p.Rules.Exclude) > MaxEngineGlobs {
		return fmt.Errorf("bot: engine_params.rules.exclude 超过 %d 条", MaxEngineGlobs)
	}
	globs = append(append([]string{}, p.Rules.Include...), p.Rules.Exclude...)
	for i, g := range globs {
		g = strings.TrimSpace(g)
		if g == "" {
			return fmt.Errorf("bot: engine_params.rules glob[%d] 为空", i)
		}
		if len(g) > MaxEnginePatternByte {
			return fmt.Errorf("bot: engine_params.rules glob[%d] 超过 %d 字节", i, MaxEnginePatternByte)
		}
		if strings.ContainsAny(g, "\x00\r\n") {
			return fmt.Errorf("bot: engine_params.rules glob[%d] 含控制字符", i)
		}
	}
	if len(p.Rules.Rules) > MaxEngineRules {
		return fmt.Errorf("bot: engine_params.rules.rules 超过 %d 条", MaxEngineRules)
	}
	for i, r := range p.Rules.Rules {
		path := strings.TrimSpace(r.Path)
		if path == "" {
			return fmt.Errorf("bot: engine_params.rules.rules[%d].path 为空", i)
		}
		if len(path) > MaxEnginePatternByte {
			return fmt.Errorf("bot: engine_params.rules.rules[%d].path 超过 %d 字节", i, MaxEnginePatternByte)
		}
		if strings.ContainsAny(path, "\x00\r\n") {
			return fmt.Errorf("bot: engine_params.rules.rules[%d].path 含控制字符", i)
		}
		rule := strings.TrimSpace(r.Rule)
		if rule == "" {
			return fmt.Errorf("bot: engine_params.rules.rules[%d].rule 为空", i)
		}
		if len(rule) > MaxEngineRuleByte {
			return fmt.Errorf("bot: engine_params.rules.rules[%d].rule 超过 %d 字节", i, MaxEngineRuleByte)
		}
	}
	return nil
}
