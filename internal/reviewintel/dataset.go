package reviewintel

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/yi-nology/argus/internal/evalq"
)

// Dataset 统一 benchmark 数据集：cases 归一为 evalq.Case（指标单源），
// annotations 为人工误报/采纳标注（与线上 feedback 表同词表）。
type Dataset struct {
	Description string       `json:"description,omitempty"`
	Cases       []evalq.Case `json:"cases"`
	Annotations []Annotation `json:"annotations,omitempty"`
	// Digest canonical JSON（排序后的 cases+annotations）的 sha256：可复现对比锚。
	Digest string `json:"digest"`
}

// LoadOptions 数据集装载配置。Dir 内的 *.yaml 为 intel case 集（含 cases 段）；
// GoldenDir 可选（复用 eval/golden）；AnnotationsPath 空则尝试 Dir/feedback_annotations.json
// （不存在视为无标注，属常态）。
type LoadOptions struct {
	Dir             string
	GoldenDir       string
	AnnotationsPath string
}

type intelDatasetFile struct {
	Description string       `yaml:"description"`
	Cases       []evalq.Case `yaml:"cases"`
}

type goldenFile struct {
	Name     string `yaml:"name"`
	SkipReal bool   `yaml:"skip_real"`
	Pr       struct {
		Title string `yaml:"title"`
	} `yaml:"pr"`
	ChangedFiles []struct {
		Path string `yaml:"path"`
		Diff string `yaml:"diff"`
	} `yaml:"changed_files"`
	Expect struct {
		Verdict     string   `yaml:"verdict"`
		MustFind    []string `yaml:"must_find"`
		MustNotFind []string `yaml:"must_not_find"`
	} `yaml:"expect"`
}

// LoadDataset 装载统一数据集：Dir 下 *.yaml → GoldenDir（可选）→ annotations。
// 结果按 id 幂等排序、重复 id 报错、词表/结构经 evalq.Dataset.Validate 校验。
func LoadDataset(opts LoadOptions) (*Dataset, error) {
	if strings.TrimSpace(opts.Dir) == "" {
		return nil, fmt.Errorf("reviewintel: 数据集目录不能为空")
	}
	ds := &Dataset{}
	var descs []string
	entries, err := filepath.Glob(filepath.Join(opts.Dir, "*.yaml"))
	if err != nil {
		return nil, fmt.Errorf("reviewintel: 扫描数据集目录: %w", err)
	}
	slices.Sort(entries)
	if len(entries) == 0 {
		return nil, fmt.Errorf("reviewintel: 数据集目录 %s 无 yaml 夹具（%w）", opts.Dir, fs.ErrNotExist)
	}
	for _, path := range entries {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("reviewintel: 读 %s: %w", path, err)
		}
		var f intelDatasetFile
		if err := yaml.Unmarshal(raw, &f); err != nil {
			return nil, fmt.Errorf("reviewintel: 解析 %s: %w", path, err)
		}
		if len(f.Cases) == 0 {
			return nil, fmt.Errorf("reviewintel: %s 无 cases（数据集文件不得为空）", path)
		}
		if d := strings.TrimSpace(f.Description); d != "" {
			descs = append(descs, d)
		}
		ds.Cases = append(ds.Cases, f.Cases...)
	}
	ds.Description = strings.Join(descs, "；")
	if strings.TrimSpace(opts.GoldenDir) != "" {
		gcases, err := LoadGoldenCases(opts.GoldenDir)
		if err != nil {
			return nil, err
		}
		ds.Cases = append(ds.Cases, gcases...)
	}
	annPath := strings.TrimSpace(opts.AnnotationsPath)
	if annPath == "" {
		candidate := filepath.Join(opts.Dir, "feedback_annotations.json")
		if _, err := os.Stat(candidate); err == nil {
			annPath = candidate
		}
	}
	if annPath != "" {
		anns, err := loadAnnotations(annPath)
		if err != nil {
			return nil, err
		}
		ds.Annotations = anns
	}
	if err := ds.finalize(); err != nil {
		return nil, err
	}
	return ds, nil
}

// LoadGoldenCases 复用 eval/golden 夹具为 benchmark case：只读取
// name/pr/changed_files/expect；expect.must_find 的字符串归一为 FindingExpect.Kind；
// skip_real 夹具（真实模型不适用）不计入。按 id 排序。
func LoadGoldenCases(dir string) ([]evalq.Case, error) {
	entries, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, fmt.Errorf("reviewintel: 扫描 golden 目录: %w", err)
	}
	slices.Sort(entries)
	if len(entries) == 0 {
		return nil, fmt.Errorf("reviewintel: golden 目录 %s 无夹具", dir)
	}
	out := make([]evalq.Case, 0, len(entries))
	for _, path := range entries {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("reviewintel: 读 golden %s: %w", path, err)
		}
		var gf goldenFile
		if err := yaml.Unmarshal(raw, &gf); err != nil {
			return nil, fmt.Errorf("reviewintel: 解析 golden %s: %w", path, err)
		}
		if gf.SkipReal || strings.TrimSpace(gf.Name) == "" {
			continue
		}
		var diff strings.Builder
		for _, cf := range gf.ChangedFiles {
			if d := strings.TrimSpace(cf.Diff); d != "" {
				diff.WriteString(d)
				diff.WriteString("\n")
			}
		}
		if diff.Len() == 0 {
			continue
		}
		c := evalq.Case{
			ID:       strings.TrimSpace(gf.Name),
			Language: "golden",
			Title:    strings.TrimSpace(gf.Pr.Title),
			Label:    evalq.LabelStandard,
			Source:   "eval/golden/" + filepath.Base(path),
			Diff:     diff.String(),
			Expect: evalq.Expectation{
				Verdict:     strings.TrimSpace(gf.Expect.Verdict),
				MustFind:    kindsOf(gf.Expect.MustFind),
				MustNotFind: kindsOf(gf.Expect.MustNotFind),
			},
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("reviewintel: golden 目录 %s 无可用夹具（全部 skip_real 或缺 diff）", dir)
	}
	return out, nil
}

func kindsOf(ss []string) []evalq.FindingExpect {
	if len(ss) == 0 {
		return nil
	}
	out := make([]evalq.FindingExpect, 0, len(ss))
	for _, s := range ss {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		out = append(out, evalq.FindingExpect{Kind: s})
	}
	return out
}

// finalize 排序 + 校验 + digest 计算（LoadDataset 与手动构造数据集共用）。
func (d *Dataset) finalize() error {
	slices.SortFunc(d.Cases, func(a, b evalq.Case) int { return strings.Compare(a.ID, b.ID) })
	for i := 1; i < len(d.Cases); i++ {
		if d.Cases[i].ID == d.Cases[i-1].ID {
			return fmt.Errorf("reviewintel: 数据集 case id 重复: %s", d.Cases[i].ID)
		}
	}
	// 复用 evalq 完整性校验（id/label/verdict/diff 单源）。
	if err := (&evalq.Dataset{Cases: d.Cases}).Validate(); err != nil {
		return fmt.Errorf("reviewintel: 数据集校验失败: %w", err)
	}
	if err := validateAnnotations(d.Annotations); err != nil {
		return err
	}
	slices.SortFunc(d.Annotations, func(a, b Annotation) int { return a.compare(b) })
	return d.computeDigest()
}

// computeDigest 基于排序后的 cases + annotations 求 canonical JSON 摘要。
func (d *Dataset) computeDigest() error {
	payload := struct {
		Cases       []evalq.Case `json:"cases"`
		Annotations []Annotation `json:"annotations,omitempty"`
	}{Cases: d.Cases, Annotations: d.Annotations}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("reviewintel: 计算数据集摘要: %w", err)
	}
	sum := sha256.Sum256(raw)
	d.Digest = hex.EncodeToString(sum[:])
	return nil
}
