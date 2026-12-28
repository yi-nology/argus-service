package reviewintel

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
)

// 人工标注词表（与线上 finding_feedbacks.label 同源，storage/service 校验复用）。
const (
	LabelFalsePositive = "false_positive"
	LabelTruePositive  = "true_positive"
	LabelByDesign      = "by_design"
	LabelUnclear       = "unclear"
)

// LabelKeys 标注词表（有序）。
func LabelKeys() []string {
	return []string{LabelFalsePositive, LabelTruePositive, LabelByDesign, LabelUnclear}
}

// ValidLabel 标注词表校验。
func ValidLabel(label string) bool {
	return slices.Contains(LabelKeys(), strings.TrimSpace(label))
}

// Annotation 一条人工标注（case 级 finding 归属 bot/harness/model）。
type Annotation struct {
	CaseID    string `json:"case_id" yaml:"case_id"`
	File      string `json:"file,omitempty" yaml:"file,omitempty"`
	Kind      string `json:"kind,omitempty" yaml:"kind,omitempty"`
	Bot       string `json:"bot,omitempty" yaml:"bot,omitempty"`
	Harness   string `json:"harness,omitempty" yaml:"harness,omitempty"`
	Model     string `json:"model,omitempty" yaml:"model,omitempty"`
	Label     string `json:"label" yaml:"label"`
	Annotator string `json:"annotator,omitempty" yaml:"annotator,omitempty"`
	Note      string `json:"note,omitempty" yaml:"note,omitempty"`
}

func (a Annotation) compare(b Annotation) int {
	keys := func(x Annotation) [7]string {
		return [7]string{x.CaseID, x.Bot, x.Harness, x.Model, x.File, x.Kind, x.Label}
	}
	ka, kb := keys(a), keys(b)
	for i := range ka {
		if c := strings.Compare(ka[i], kb[i]); c != 0 {
			return c
		}
	}
	if c := strings.Compare(a.Annotator, b.Annotator); c != 0 {
		return c
	}
	return strings.Compare(a.Note, b.Note)
}

func validateAnnotations(anns []Annotation) error {
	for i, a := range anns {
		if strings.TrimSpace(a.CaseID) == "" {
			return fmt.Errorf("reviewintel: annotations[%d] 缺 case_id", i)
		}
		if !ValidLabel(a.Label) {
			return fmt.Errorf("reviewintel: annotations[%d] label=%q 非法（词表 %v）", i, a.Label, LabelKeys())
		}
	}
	return nil
}

type annotationsFile struct {
	SchemaVersion string       `json:"schema_version,omitempty"`
	Annotations   []Annotation `json:"annotations"`
}

func loadAnnotations(path string) ([]Annotation, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reviewintel: 读标注文件 %s: %w", path, err)
	}
	var f annotationsFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("reviewintel: 解析标注文件 %s: %w", path, err)
	}
	return f.Annotations, nil
}

// FeedbackBucket 按 bot/harness/model 聚合的人工标注计数。
type FeedbackBucket struct {
	Bot           string `json:"bot,omitempty"`
	Harness       string `json:"harness,omitempty"`
	Model         string `json:"model,omitempty"`
	TruePositive  int    `json:"true_positive"`
	FalsePositive int    `json:"false_positive"`
	Other         int    `json:"other"`
	Total         int    `json:"total"`
	// FPRate = FP/(TP+FP)；无有效标注（分母 0）置 0。
	FPRate float64 `json:"fp_rate"`
}

// FeedbackStats 标注汇总（基准维度 + Bot 维度）。
type FeedbackStats struct {
	Total         int              `json:"total"`
	TruePositive  int              `json:"true_positive"`
	FalsePositive int              `json:"false_positive"`
	Other         int              `json:"other"`
	FPRate        float64          `json:"fp_rate"`
	ByBot         []FeedbackBucket `json:"by_bot"`
}

// SummarizeAnnotations 汇总人工标注（确定性排序；零分母置 0）。
func SummarizeAnnotations(anns []Annotation) FeedbackStats {
	var out FeedbackStats
	type key struct{ bot, harness, model string }
	buckets := map[key]*FeedbackBucket{}
	for _, a := range anns {
		out.Total++
		switch a.Label {
		case LabelTruePositive:
			out.TruePositive++
		case LabelFalsePositive:
			out.FalsePositive++
		default:
			out.Other++
		}
		k := key{bot: strings.TrimSpace(a.Bot), harness: strings.TrimSpace(a.Harness),
			model: strings.TrimSpace(a.Model)}
		b := buckets[k]
		if b == nil {
			b = &FeedbackBucket{Bot: k.bot, Harness: k.harness, Model: k.model}
			buckets[k] = b
		}
		b.Total++
		switch a.Label {
		case LabelTruePositive:
			b.TruePositive++
		case LabelFalsePositive:
			b.FalsePositive++
		default:
			b.Other++
		}
	}
	out.FPRate = ratio(out.FalsePositive, out.TruePositive+out.FalsePositive)
	for _, b := range buckets {
		b.FPRate = ratio(b.FalsePositive, b.TruePositive+b.FalsePositive)
		out.ByBot = append(out.ByBot, *b)
	}
	slices.SortFunc(out.ByBot, func(a, b FeedbackBucket) int {
		if c := strings.Compare(a.Bot, b.Bot); c != 0 {
			return c
		}
		if c := strings.Compare(a.Harness, b.Harness); c != 0 {
			return c
		}
		return strings.Compare(a.Model, b.Model)
	})
	return out
}

// ratio 零分母安全比值。
func ratio(num, den int) float64 {
	if den == 0 {
		return 0
	}
	return float64(num) / float64(den)
}

// FeedbackCount 线上反馈表聚合行（bot/harness 维度；runner 从 storage 转换后合并）。
type FeedbackCount struct {
	Bot     string
	Harness string
	Label   string
	Count   int
}
