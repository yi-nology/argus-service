// route_test.go —— V15 步骤级风险路由配置（candidates / route_policy）校验与归一。

package reviewflow

import (
	"encoding/json"
	"strings"
	"testing"
)

func fwPtr(v float64) *float64 { return &v }

func routeCfg(step Step) Config {
	return Config{
		SchemaVersion: SchemaV1, Slug: "wf-route", Name: "路由测试工作流",
		Steps: []Step{step},
	}
}

func TestValidateRouteCandidatesOK(t *testing.T) {
	cfg := routeCfg(Step{
		ID: "review", Bot: "go-expert",
		Candidates:  []string{" go-expert ", "deep-reviewer"},
		RoutePolicy: &RoutePolicy{RiskLevel: " HIGH ", MaxCostUSD: 0.05, MinAccuracy: 0.8, MinCases: 3, FeedbackWeight: fwPtr(0.4), Weights: &RouteWeights{Accuracy: 1}},
	})
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid route config rejected: %v", err)
	}
	step := cfg.Steps[0]
	if step.Candidates[0] != "go-expert" || step.RoutePolicy.RiskLevel != "high" {
		t.Fatalf("normalize: candidates=%v risk=%q", step.Candidates, step.RoutePolicy.RiskLevel)
	}
	raw, _ := json.Marshal(cfg)
	parsed, err := ParseConfig(raw)
	if err != nil {
		t.Fatalf("strict parse: %v", err)
	}
	if len(parsed.Steps[0].Candidates) != 2 || parsed.Steps[0].RoutePolicy == nil {
		t.Fatalf("roundtrip lost route fields: %+v", parsed.Steps[0])
	}
}

func TestEffectiveCandidatesBackwardCompat(t *testing.T) {
	if got := (Step{Bot: "solo-bot"}).EffectiveCandidates(); len(got) != 1 || got[0] != "solo-bot" {
		t.Fatalf("单 Bot 回落: %v", got)
	}
	if got := (Step{Bot: "solo-bot", Candidates: []string{"other", "solo-bot"}}).EffectiveCandidates(); len(got) != 2 ||
		got[0] != "solo-bot" || got[1] != "other" {
		t.Fatalf("默认 bot 恒为首位、其余按配置顺序: %v", got)
	}
}

func TestValidateRouteRejects(t *testing.T) {
	cases := map[string]Step{
		"policy without candidates": {ID: "s", Bot: "go-expert", RoutePolicy: &RoutePolicy{RiskLevel: "low"}},
		"candidates missing bot":    {ID: "s", Bot: "go-expert", Candidates: []string{"other-bot"}},
		"duplicate candidate":       {ID: "s", Bot: "go-expert", Candidates: []string{"go-expert", "go-expert"}},
		"bad candidate slug":        {ID: "s", Bot: "go-expert", Candidates: []string{"go-expert", "Bad_Slug"}},
		"too many candidates":       {ID: "s", Bot: "go-expert", Candidates: append([]string{"go-expert"}, manyCandidates(MaxCandidates)...)},
		"bad risk level":            {ID: "s", Bot: "go-expert", Candidates: []string{"go-expert"}, RoutePolicy: &RoutePolicy{RiskLevel: "urgent"}},
		"negative cost":             {ID: "s", Bot: "go-expert", Candidates: []string{"go-expert"}, RoutePolicy: &RoutePolicy{MaxCostUSD: -0.1}},
		"cost overflow":             {ID: "s", Bot: "go-expert", Candidates: []string{"go-expert"}, RoutePolicy: &RoutePolicy{MaxCostUSD: 5000}},
		"min accuracy overflow":     {ID: "s", Bot: "go-expert", Candidates: []string{"go-expert"}, RoutePolicy: &RoutePolicy{MinAccuracy: 1.2}},
		"negative min cases":        {ID: "s", Bot: "go-expert", Candidates: []string{"go-expert"}, RoutePolicy: &RoutePolicy{MinCases: -1}},
		"feedback weight overflow":  {ID: "s", Bot: "go-expert", Candidates: []string{"go-expert"}, RoutePolicy: &RoutePolicy{FeedbackWeight: fwPtr(1.5)}},
		"negative weights":          {ID: "s", Bot: "go-expert", Candidates: []string{"go-expert"}, RoutePolicy: &RoutePolicy{Weights: &RouteWeights{Accuracy: -1, Cost: 1}}},
		"zero weights":              {ID: "s", Bot: "go-expert", Candidates: []string{"go-expert"}, RoutePolicy: &RoutePolicy{Weights: &RouteWeights{}}},
	}
	for name, step := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := routeCfg(step)
			cfg.Normalize()
			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected reject for %s", name)
			}
		})
	}
}

func manyCandidates(n int) []string {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, "cand-"+strings.Repeat("x", i+1))
	}
	return out
}
