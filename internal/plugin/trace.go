package plugin

// 需求追溯链（批 F spec）：issue→AC→代码→测试四环载荷。
// 纯数据面——挂 task Artifacts（ArtifactTraceChain），零裁决影响（不进 R5）。

import (
	"encoding/json"
	"strings"
)

// ArtifactTraceChain 追溯链 Artifacts 键。
const ArtifactTraceChain = "trace_chain"

// ACTrace.TestStatus 词表（#220）：inferred=启发式名字段配对，none=有测试面
// 但本条 AC 未配上（断链），n/a=整仓零测试面（测试映射不适用，不逐条断链）。
// covered 保留给未来覆盖率采集面（当前不产出）。
const (
	TestStatusInferred = "inferred"
	TestStatusNone     = "none"
	TestStatusNA       = "n/a"
)

// ACTrace 单条 AC 的追溯链（spec §3.1）。
type ACTrace struct {
	ACID       string   `json:"ac_id"`
	SourceRef  string   `json:"source_ref,omitempty"`  // ①环：issue 锚（spec.IssueRefs 首个）
	CodeFiles  []string `json:"code_files,omitempty"`  // ②环：ACCheck.Evidence 的 file 提取
	Tests      []string `json:"tests,omitempty"`       // ③环：启发式测试映射（inferred）
	TestStatus string   `json:"test_status,omitempty"` // inferred|none|n/a（零测试面不适用）
	CodeStatus string   `json:"code_status,omitempty"` // implemented|missing|...（ACCheck 态）
}

// TraceChain 追溯链整体（挂 Artifacts 的 JSON 载荷）。
type TraceChain struct {
	SourceRef   string    `json:"source_ref,omitempty"`   // ①环锚（spec.IssueRefs 拼接）
	TestsAbsent bool      `json:"tests_absent,omitempty"` // 整仓零测试面：测试映射不适用（#220）
	Traces      []ACTrace `json:"traces"`
	Broken      []string  `json:"broken,omitempty"` // 断链摘要（spec §3.2 三类）
}

// BuildTraceChain 追溯链产出（finish 步骤，与 verifyFindingsEvidence 同层）：
//   - ①锚：spec.IssueRefs（可选，空=无锚不阻断）
//   - ②代码映射：ACCheck.Evidence 提取 file（实现态才带——missing 无映射）
//   - ③测试映射：changed 中多语言测试文件（见 trace_testmap.go）按 stem 词边界
//     /路径段启发式配对——**inferred 不冒充证明**（spec §2.3 纪律）；
//     整仓零测试面时 TestsAbsent=true，逐条 TestStatus=n/a，不记 no_test_mapping（#220）
//   - ④证据态：有测试面却未配上的 AC（TestStatus=none）进 Broken（断链只报告零裁决影响）
func BuildTraceChain(spec *RequirementSpec, report *ComplianceReport, changed []string) *TraceChain {
	if spec == nil {
		return nil
	}
	tc := &TraceChain{SourceRef: strings.Join(spec.IssueRefs, ",")}
	type testCand struct {
		path string
		stem string
	}
	var tests []testCand
	seen := map[string]bool{}
	for _, f := range changed {
		if !isTestPath(f) {
			continue
		}
		key := normalizeRepoPath(f)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		// 支撑/夹具文件计入测试面，但 stem 为空不参与配对（不猜归属）。
		tests = append(tests, testCand{path: f, stem: testStem(f)})
	}
	hasTestSurface := len(tests) > 0
	tc.TestsAbsent = !hasTestSurface
	checks := map[string]ACCheck{}
	if report != nil {
		for _, c := range report.Checks {
			checks[c.ID] = c
		}
	}
	for _, ac := range spec.ACs {
		tr := ACTrace{ACID: ac.ID, SourceRef: tc.SourceRef}
		if c, ok := checks[ac.ID]; ok {
			tr.CodeStatus = c.Status
			// ②：Evidence 形如 file:line —— 提取 file 段
			if c.Evidence != "" {
				part := c.Evidence
				if i := strings.Index(part, ":"); i > 0 {
					part = part[:i]
				}
				for _, tok := range strings.Fields(part) {
					if tok != "" && !strings.Contains(tok, " ") {
						tr.CodeFiles = append(tr.CodeFiles, tok)
					}
				}
			}
		}
		// ③启发式：AC 文本/证据文件与测试文件 stem 配对（inferred）。
		for _, tf := range tests {
			if tf.stem == "" {
				continue
			}
			if matchesStemText(ac.Text, tf.stem) || matchesStemFiles(tr.CodeFiles, tf.stem) {
				tr.Tests = append(tr.Tests, tf.path)
				tr.TestStatus = TestStatusInferred
			}
		}
		if tr.TestStatus == "" {
			if hasTestSurface {
				// 有测试面却没配上 = 真断链
				tr.TestStatus = TestStatusNone
				tc.Broken = append(tc.Broken, ac.ID+":no_test_mapping")
			} else {
				// 整仓零测试面 = 测试映射不适用，不逐条记账
				tr.TestStatus = TestStatusNA
			}
		}
		if tr.CodeStatus == ACMissing {
			tc.Broken = append(tc.Broken, ac.ID+":code_missing")
		}
		tc.Traces = append(tc.Traces, tr)
	}
	return tc
}

// TraceChainOf 从 Artifacts JSON 反解（渲染/出口消费面）；缺位返回 nil。
func TraceChainOf(artifacts map[string]string) *TraceChain {
	raw, ok := artifacts[ArtifactTraceChain]
	if !ok || raw == "" {
		return nil
	}
	var tc TraceChain
	if err := json.Unmarshal([]byte(raw), &tc); err != nil {
		return nil
	}
	return &tc
}
