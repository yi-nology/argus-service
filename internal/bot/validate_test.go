package bot

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateRejects(t *testing.T) {
	longName := strings.Repeat("名", MaxNameBytes+1)
	longDesc := strings.Repeat("描", MaxDescriptionBytes+1)
	longInstr := strings.Repeat("a", MaxInstructionsBytes+1)

	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"schema", func(c *Config) { c.SchemaVersion = "" }, "schema_version"},
		{"slug empty", func(c *Config) { c.Slug = "" }, "slug"},
		{"slug upper", func(c *Config) { c.Slug = "Go-Expert" }, "slug"},
		{"slug short", func(c *Config) { c.Slug = "a" }, "slug"},
		{"name empty", func(c *Config) { c.Name = "  " }, "name"},
		{"name long", func(c *Config) { c.Name = longName }, "name"},
		{"description long", func(c *Config) { c.Description = longDesc }, "description"},
		{"role", func(c *Config) { c.Role = "unknown" }, "role"},
		{"harness empty", func(c *Config) { c.Harness = " " }, "harness"},
		{"harness long", func(c *Config) { c.Harness = strings.Repeat("h", MaxHarnessBytes+1) }, "harness"},
		{"execution mode", func(c *Config) { c.ExecutionMode = "parallel" }, "execution_mode"},
		{"gate mode", func(c *Config) { c.GateMode = "advisoryy" }, "gate_mode"},
		{"instructions long", func(c *Config) { c.Instructions = longInstr }, "instructions"},
		{"blocking no instructions", func(c *Config) { c.GateMode = GateBlocking; c.Instructions = "" }, "instructions"},
		{"skill refs empty item", func(c *Config) { c.SkillRefs = []string{"ok", " "} }, "skill_refs"},
		{"skill refs dup", func(c *Config) { c.SkillRefs = []string{"a", "a"} }, "重复"},
		{"skill refs too many", func(c *Config) {
			c.SkillRefs = make([]string, MaxSkillRefs+1)
			for i := range c.SkillRefs {
				c.SkillRefs[i] = "s"
			}
		}, "skill_refs"},
		{"path absolute", func(c *Config) { c.Triggers.Paths = []string{"/etc/passwd"} }, "相对路径"},
		{"path dotdot", func(c *Config) { c.Triggers.Paths = []string{"a/../b"} }, "上级目录"},
		{"path backslash", func(c *Config) { c.Triggers.Paths = []string{`a\b`} }, "反斜杠"},
		{"path empty", func(c *Config) { c.Triggers.Paths = []string{" "} }, "不能为空"},
		{"label empty", func(c *Config) { c.Triggers.Labels = []string{""} }, "不能为空"},
		{"event bad", func(c *Config) { c.Triggers.Events = []string{"push"} }, "events"},
		{"paths too many", func(c *Config) {
			c.Triggers.Paths = make([]string, MaxTriggerPaths+1)
			for i := range c.Triggers.Paths {
				c.Triggers.Paths[i] = "**/*.go"
			}
		}, "paths"},
		{"labels too many", func(c *Config) {
			c.Triggers.Labels = make([]string, MaxTriggerLabels+1)
			for i := range c.Triggers.Labels {
				c.Triggers.Labels[i] = "x"
			}
		}, "labels"},
		{"events too many", func(c *Config) {
			c.Triggers.Events = make([]string, MaxTriggerEvents+1)
			for i := range c.Triggers.Events {
				c.Triggers.Events[i] = EventCROpened
			}
		}, "events"},
		{"timeout low", func(c *Config) { c.Execution.TimeoutSeconds = MinTimeoutSeconds - 1 }, "timeout_seconds"},
		{"timeout high", func(c *Config) { c.Execution.TimeoutSeconds = MaxTimeoutSeconds + 1 }, "timeout_seconds"},
		{"sandbox", func(c *Config) { c.Execution.Sandbox = "container" }, "sandbox"},
		{"review n", func(c *Config) { c.Execution.MaxReviewN = MaxReviewN + 1 }, "max_review_n"},
		{"model slash", func(c *Config) { c.Model = "org/model" }, "model"},
		{"model dotdot", func(c *Config) { c.Model = "a..b" }, "model"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig(t)
			tc.mutate(&cfg)
			err := cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestValidateAcceptsOptionalEmpty(t *testing.T) {
	cfg := Config{
		SchemaVersion: SchemaV1,
		Slug:          "general-reviewer",
		Name:          "General",
		Role:          RoleGeneral,
		Harness:       "builtin",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("optional-empty config should pass: %v", err)
	}
	if cfg.EffectiveExecutionMode() != ExecutionNative || cfg.EffectiveGateMode() != GateAdvisory {
		t.Fatal("effective defaults mismatch")
	}
}

func TestValidateEventWhitelist(t *testing.T) {
	cfg := validConfig(t)
	cfg.Triggers.Events = []string{EventCROpened, EventCRSynchronized}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid events rejected: %v", err)
	}
}

func TestSandboxRank(t *testing.T) {
	if SandboxRank(SandboxReadonly) >= SandboxRank(SandboxWrite) {
		t.Fatal("readonly must be narrower than write")
	}
	if SandboxRank(SandboxWrite) >= SandboxRank(SandboxNetwork) {
		t.Fatal("write must be narrower than network")
	}
	if SandboxRank("bogus") != SandboxRank(SandboxReadonly) {
		t.Fatal("unknown sandbox must fall back to readonly rank")
	}
}

// B2 规则专岗：engine_params 白名单校验矩阵（effort 词表 / 规则集形状 / 上限）。
func TestValidateEngineParams(t *testing.T) {
	base := func() Config {
		return Config{
			SchemaVersion: "argus.bot/v1", Slug: "ocr-security", Name: "安全岗",
			Role: RoleSecurity, Harness: "ocr", GateMode: GateAdvisory,
		}
	}
	ok := base()
	ok.EngineParams = &EngineParams{
		Effort: EffortHigh,
		Rules: &RuleSet{
			Include: []string{"src/**"},
			Exclude: []string{"**/*.gen.go"},
			Rules: []RuleEntry{
				{Path: "**/*", Rule: "安全审查：硬编码密钥/越权/缺鉴权", MergeSystemRule: true},
				{Path: "**/auth/**", Rule: "会话固定与令牌生命周期专项"},
			},
		},
	}
	if err := ok.Validate(); err != nil {
		t.Fatalf("合法 engine_params 被拒: %v", err)
	}
	if err := base().Validate(); err != nil {
		t.Fatalf("nil engine_params 应合法: %v", err)
	}

	rejects := []struct {
		name   string
		mutate func(*EngineParams)
		want   string
	}{
		{"effort 词表外", func(p *EngineParams) { p.Effort = "ultra" }, "effort"},
		{"glob 空", func(p *EngineParams) { p.Rules.Include = []string{" "} }, "为空"},
		{"rule path 空", func(p *EngineParams) { p.Rules.Rules[0].Path = "" }, "path 为空"},
		{"rule 文本空", func(p *EngineParams) { p.Rules.Rules[0].Rule = " " }, "rule 为空"},
		{"glob 控制字符", func(p *EngineParams) { p.Rules.Include = []string{"a\nb"} }, "控制字符"},
		{"规则条数超限", func(p *EngineParams) {
			p.Rules.Rules = make([]RuleEntry, MaxEngineRules+1)
			for i := range p.Rules.Rules {
				p.Rules.Rules[i] = RuleEntry{Path: "**/*", Rule: "r"}
			}
		}, "超过"},
		{"glob 超长", func(p *EngineParams) {
			p.Rules.Include = []string{strings.Repeat("a", MaxEnginePatternByte+1)}
		}, "超过"},
		{"rule 文本超长", func(p *EngineParams) {
			p.Rules.Rules[0].Rule = strings.Repeat("r", MaxEngineRuleByte+1)
		}, "超过"},
		{"总量超限", func(p *EngineParams) {
			p.Rules.Rules[0].Rule = strings.Repeat("r", MaxEngineParamsByte)
		}, "上限"},
	}
	for _, tc := range rejects {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base()
			p := &EngineParams{Effort: EffortLow, Rules: &RuleSet{
				Rules: []RuleEntry{{Path: "**/*", Rule: "x"}},
			}}
			tc.mutate(p)
			cfg.EngineParams = p
			err := cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("应拒且含 %q: %v", tc.want, err)
			}
		})
	}
	// ParseConfig 未知字段仍拒（engine_params 是已知字段可解析）。
	if _, err := ParseConfig([]byte(`{"schema_version":"argus.bot/v1","slug":"sl","name":"n","role":"general","harness":"ocr","engine_params":{"effort":"low","rules":{"rules":[{"path":"**/*","rule":"r"}]}}}`)); err != nil {
		t.Fatalf("含 engine_params 的配置应可解析: %v", err)
	}
	if _, err := ParseConfig([]byte(`{"schema_version":"argus.bot/v1","slug":"sl","name":"n","role":"general","harness":"ocr","engine_params":{"cmd":["rm","-rf"]}}`)); err == nil {
		t.Fatal("engine_params 未知字段应拒（白名单）")
	}
}

// B4 专岗规则集样例（与 OCR 专岗设计稿 §3.1 样例同源）：安全岗叠加规则
// 必须可解析、可校验、随 bot 版本冻结（round-trip 语义稳定）。
func TestSpecialistRuleSetExample(t *testing.T) {
	example := `{
		"schema_version": "argus.bot/v1",
		"slug": "ocr-security",
		"name": "安全审计岗（OCR）",
		"role": "security",
		"harness": "ocr",
		"gate_mode": "blocking",
		"instructions": "审查注入/越权/密钥泄漏/SSRF；每个问题给出代码证据与可利用性判断。",
		"engine_params": {
			"effort": "high",
			"rules": {
				"rules": [
					{
						"path": "**/*",
						"rule": "安全审查：硬编码密钥、未校验重定向、缺失鉴权检查。",
						"merge_system_rule": true
					},
					{
						"path": "**/auth/**",
						"rule": "会话固定、令牌生命周期与权限提升专项。"
					}
				]
			}
		}
	}`
	cfg, err := ParseConfig([]byte(example))
	if err != nil {
		t.Fatalf("文档样例应可解析: %v", err)
	}
	if cfg.EngineParams == nil || cfg.EngineParams.Effort != EffortHigh {
		t.Fatalf("effort 未进配置: %+v", cfg.EngineParams)
	}
	rs := cfg.EngineParams.Rules
	if rs == nil || len(rs.Rules) != 2 || !rs.Rules[0].MergeSystemRule || rs.Rules[1].Path != "**/auth/**" {
		t.Fatalf("规则集形状失真: %+v", rs)
	}
	// round-trip：序列化后仍过校验（导出/导入不漂移）。
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseConfig(raw); err != nil {
		t.Fatalf("round-trip 应可解析: %v", err)
	}
}
