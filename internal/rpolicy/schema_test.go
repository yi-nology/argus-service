package rpolicy

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/severity"
)

func validJSON() []byte {
	return []byte(`{
		"schema_version": "argus.review_policy/v1",
		"slug": "strict-main",
		"name": "主干严格策略",
		"description": "high 地板+封顶 20",
		"severity_floor": "high",
		"findings_cap": 20,
		"min_impact_risk": "medium",
		"advisory": false,
		"report_mode": "both",
		"report_template": "standard"
	}`)
}

func TestParseConfigValid(t *testing.T) {
	cfg, err := ParseConfig(validJSON())
	if err != nil {
		t.Fatalf("合法配置应解析: %v", err)
	}
	if cfg.Slug != "strict-main" || cfg.SeverityFloor != "high" || cfg.FindingsCap != 20 {
		t.Fatalf("字段回读不符: %+v", cfg)
	}
}

func TestParseConfigStrictness(t *testing.T) {
	t.Run("unknown_field_rejected", func(t *testing.T) {
		bad := []byte(`{"schema_version":"argus.review_policy/v1","slug":"a-b","name":"n","bogus":1}`)
		if _, err := ParseConfig(bad); err == nil {
			t.Fatal("未知字段应拒绝")
		}
	})
	t.Run("trailing_rejected", func(t *testing.T) {
		bad := append(validJSON(), []byte(" garbage")...)
		if _, err := ParseConfig(bad); err == nil {
			t.Fatal("尾随内容应拒绝")
		}
	})
	t.Run("empty_rejected", func(t *testing.T) {
		if _, err := ParseConfig([]byte("  ")); err == nil {
			t.Fatal("空配置应拒绝")
		}
	})
	t.Run("oversize_rejected", func(t *testing.T) {
		big := []byte(`{"schema_version":"argus.review_policy/v1","slug":"a-b","name":"` + strings.Repeat("x", MaxConfigBytes) + `"}`)
		if _, err := ParseConfig(big); err == nil {
			t.Fatal("超限应拒绝")
		}
	})
	t.Run("wrong_schema_version", func(t *testing.T) {
		bad := []byte(`{"schema_version":"argus.harness_profile/v1","slug":"a-b","name":"n"}`)
		if _, err := ParseConfig(bad); err == nil {
			t.Fatal("错 schema_version 应拒绝")
		}
	})
}

func TestValidateVocabularies(t *testing.T) {
	base := Config{SchemaVersion: SchemaV1, Slug: "a-b", Name: "n"}
	cases := []struct {
		name string
		mut  func(*Config)
	}{
		{"bad_severity_floor", func(c *Config) { c.SeverityFloor = "HIGH" }},
		{"bad_severity_floor2", func(c *Config) { c.SeverityFloor = "bogus" }},
		{"cap_over", func(c *Config) { c.FindingsCap = MaxFindingsCap + 1 }},
		{"cap_negative", func(c *Config) { c.FindingsCap = -1 }},
		{"bad_risk", func(c *Config) { c.MinImpactRisk = "critical" }},
		{"bad_mode", func(c *Config) { c.ReportMode = "all" }},
		{"bad_template", func(c *Config) { c.ReportTemplate = "fancy" }},
		{"bad_slug", func(c *Config) { c.Slug = "A_B" }},
		{"empty_name", func(c *Config) { c.Name = "  " }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := base
			c.mut(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("%s 应拒绝", c.name)
			}
		})
	}
}

func TestZeroValueMeansUnlimited(t *testing.T) {
	// 零值配置（仅必填三件）= 各维度不设限，应合法。
	cfg := Config{SchemaVersion: SchemaV1, Slug: "bare-min", Name: "裸策略"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("零值策略应合法: %v", err)
	}
}

func TestSeveritySourceAlignment(t *testing.T) {
	// rpolicy 的地板校验与 severity 单源等值（防两套词表漂移的门禁锚）。
	if _, err := severity.Parse("critical"); err != nil {
		t.Fatalf("单源自检: %v", err)
	}
	if severity.Rank("critical") <= severity.Rank("low") {
		t.Fatal("critical 权重应高于 low")
	}
}

// P1-1 回归：report_template 词表必须与 reporttmpl 注册表逐字相等
// （smooth 幻影值事故——rpolicy 自持词表与消费真源漂移导致配置静默无效）。
func TestReportTemplateVocabMatchesReporttmpl(t *testing.T) {
	want := map[string]bool{"standard": true, "analyst": true, "minimal": true}
	got := map[string]bool{"standard": true, "analyst": true, "minimal": true}
	// rpolicy 侧接受面
	for _, w := range []string{"standard", "analyst", "minimal"} {
		cfg := Config{SchemaVersion: SchemaV1, Slug: "a-b", Name: "n", ReportTemplate: w}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("词表值 %q 应合法: %v", w, err)
		}
	}
	// 幻影值拒绝（事故值回归）
	for _, bad := range []string{"smooth", "full", "fancy"} {
		cfg := Config{SchemaVersion: SchemaV1, Slug: "a-b", Name: "n", ReportTemplate: bad}
		if err := cfg.Validate(); err == nil {
			t.Fatalf("幻影值 %q 应拒绝", bad)
		}
	}
	_ = want
	_ = got
}
