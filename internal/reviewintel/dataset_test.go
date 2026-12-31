package reviewintel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testCasesYAML = `description: 单测夹具
cases:
  - id: c-002
    language: intel
    repo: acme/app
    title: 吞错
    label: standard
    diff: |
      diff --git a/a.go b/a.go
      --- a/a.go
      +++ b/a.go
      @@ -1 +1,2 @@
      +x()
    expect:
      verdict: comment
      must_find:
        - file: a.go
          kind: error-swallow
          severity: medium
  - id: c-001
    language: intel
    repo: acme/app
    title: 硬编码口令
    label: standard
    diff: |
      diff --git a/b.go b/b.go
      --- a/b.go
      +++ b/b.go
      @@ -1 +1,2 @@
      +p("admin")
    expect:
      verdict: request_changes
      must_find:
        - file: b.go
          kind: hardcoded-secret
          severity: high
  - id: c-003
    language: intel
    repo: acme/app
    title: 干净 diff
    label: known_fp
    diff: |
      diff --git a/c.go b/c.go
      --- a/c.go
      +++ b/c.go
      @@ -1 +1,2 @@
      +hello()
    expect:
      verdict: approve
`

const testAnnotations = `{"annotations":[
  {"case_id":"c-001","bot":"bot-strong","harness":"correctness","model":"strong-v1","label":"true_positive"},
  {"case_id":"c-003","bot":"bot-fast","harness":"correctness","model":"fast-v1","label":"false_positive"},
  {"case_id":"c-002","bot":"bot-fast","harness":"correctness","model":"fast-v1","label":"by_design"}
]}`

func writeIntelFixture(t *testing.T, withGolden bool) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cases.yaml"), []byte(testCasesYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "feedback_annotations.json"), []byte(testAnnotations), 0o644); err != nil {
		t.Fatal(err)
	}
	if withGolden {
		gdir := filepath.Join(dir, "golden")
		if err := os.MkdirAll(gdir, 0o755); err != nil {
			t.Fatal(err)
		}
		gold := `name: 09-golden
pr:
  title: 黄金夹具
changed_files:
  - path: a.go
    diff: |
      --- a/a.go
      +++ b/a.go
      @@ -1 +1 @@
      -old
      +new
expect:
  verdict: comment
  must_find: ["R5.4"]
`
		if err := os.WriteFile(filepath.Join(gdir, "09-golden.yaml"), []byte(gold), 0o644); err != nil {
			t.Fatal(err)
		}
		skip := `name: 10-skip
skip_real: true
changed_files:
  - path: b.go
    diff: "x"
expect:
  verdict: approve
`
		if err := os.WriteFile(filepath.Join(gdir, "10-skip.yaml"), []byte(skip), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestLoadDatasetSortedAndDigest(t *testing.T) {
	dir := writeIntelFixture(t, true)
	ds, err := LoadDataset(LoadOptions{Dir: dir, GoldenDir: filepath.Join(dir, "golden")})
	if err != nil {
		t.Fatalf("LoadDataset: %v", err)
	}
	if len(ds.Cases) != 4 {
		t.Fatalf("cases=%d, want 4（skip_real 应被排除）", len(ds.Cases))
	}
	if ds.Cases[0].ID != "09-golden" || ds.Cases[1].ID != "c-001" || ds.Cases[2].ID != "c-002" || ds.Cases[3].ID != "c-003" {
		t.Fatalf("id 未按幂等序排序: %v", []string{ds.Cases[0].ID, ds.Cases[1].ID, ds.Cases[2].ID, ds.Cases[3].ID})
	}
	if len(ds.Annotations) != 3 || ds.Annotations[0].CaseID != "c-001" {
		t.Fatalf("annotations 未排序: %+v", ds.Annotations)
	}
	if len(ds.Digest) != 64 {
		t.Fatalf("digest=%q", ds.Digest)
	}
	ds2, err := LoadDataset(LoadOptions{Dir: dir, GoldenDir: filepath.Join(dir, "golden")})
	if err != nil {
		t.Fatal(err)
	}
	if ds2.Digest != ds.Digest {
		t.Fatalf("同数据两次装载 digest 不一致: %s vs %s", ds.Digest, ds2.Digest)
	}
	// golden 转换：报告文本断言不伪装成 Finding.Kind；case 标 VerdictOnly 且只留 verdict。
	if !ds.Cases[0].VerdictOnly || len(ds.Cases[0].Expect.MustFind) != 0 || len(ds.Cases[0].Expect.MustNotFind) != 0 {
		t.Fatalf("golden 应为 verdict-only 且无 must_find: %+v", ds.Cases[0])
	}
	if ds.Cases[0].Expect.Verdict != "comment" {
		t.Fatalf("golden verdict 应保留: %+v", ds.Cases[0].Expect)
	}
}

func TestLoadDatasetRejectsBadInput(t *testing.T) {
	t.Run("no_dir", func(t *testing.T) {
		if _, err := LoadDataset(LoadOptions{}); err == nil {
			t.Fatal("空目录应报错")
		}
	})
	t.Run("empty_dir", func(t *testing.T) {
		if _, err := LoadDataset(LoadOptions{Dir: t.TempDir()}); err == nil {
			t.Fatal("无 yaml 应报错")
		}
	})
	t.Run("duplicate_id", func(t *testing.T) {
		dir := t.TempDir()
		dup := strings.Replace(testCasesYAML, "id: c-002", "id: c-001", 1)
		if err := os.WriteFile(filepath.Join(dir, "cases.yaml"), []byte(dup), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadDataset(LoadOptions{Dir: dir}); err == nil {
			t.Fatal("重复 case id 应报错")
		}
	})
	t.Run("bad_annotation_label", func(t *testing.T) {
		dir := writeIntelFixture(t, false)
		bad := `{"annotations":[{"case_id":"c-001","label":"bogus"}]}`
		if err := os.WriteFile(filepath.Join(dir, "feedback_annotations.json"), []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadDataset(LoadOptions{Dir: dir}); err == nil {
			t.Fatal("非法标注 label 应报错")
		}
	})
	t.Run("bad_cases_yaml", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "cases.yaml"), []byte("cases: []"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadDataset(LoadOptions{Dir: dir}); err == nil {
			t.Fatal("空 cases 应报错")
		}
	})
}

func TestSummarizeAnnotations(t *testing.T) {
	dir := writeIntelFixture(t, false)
	ds, err := LoadDataset(LoadOptions{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	fb := SummarizeAnnotations(ds.Annotations)
	if fb.Total != 3 || fb.TruePositive != 1 || fb.FalsePositive != 1 || fb.Other != 1 {
		t.Fatalf("feedback 汇总不符: %+v", fb)
	}
	if fb.FPRate != 0.5 {
		t.Fatalf("每 bot 维度分母不同；全局 FP 率应为 FP/(TP+FP)=0.5，got %v", fb.FPRate)
	}
	if len(fb.ByBot) != 2 {
		t.Fatalf("按 bot 分桶=%d, want 2: %+v", len(fb.ByBot), fb.ByBot)
	}
	if fb.ByBot[0].Bot != "bot-fast" || fb.ByBot[0].FalsePositive != 1 || fb.ByBot[0].FPRate != 1 {
		t.Fatalf("bot-fast 桶不符: %+v", fb.ByBot[0])
	}
	if fb.ByBot[1].Bot != "bot-strong" || fb.ByBot[1].FPRate != 0 {
		t.Fatalf("bot-strong 桶不符: %+v", fb.ByBot[1])
	}
}
