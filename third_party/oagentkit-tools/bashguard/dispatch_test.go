package bashguard

import (
	"context"
	"strings"
	"testing"

	"github.com/oagentkit/guardx/permgate"
)

// 派发器解包迁出后的等价对拍（guardx#241）。
//
// # 本文件守两件事
//
//  1. **本包的判定行为逐字不变**：UnwrapDispatch 改为转发 guardx/permgate
//     的单源后，本包历史上的解包结果必须与迁移前**逐段相同**——
//     对拍基准是冻结的历史实现（historicalUnwrapDispatch，本文件内）。
//  2. **两个消费方判定面对齐**：本包的段面与 guardx/permgate 的段面对
//     同一批命令给出同一批段；派发器形态（sudo bash -c ...）的 deny 可见性
//     在两侧一致。
//
// 历史实现**不是生产路径**：它只是把迁移前的形态钉住，让「迁移改了什么」
// 成为可断言的事实而不是记忆。

// ── 冻结的历史 bashguard 实现（迁移前的词素形态，仅作对拍基准） ──

// historicalSegTok 段内词元的原文区间（含引号定界符）。
type historicalSegTok struct{ start, end int }

// historicalPrefixProfile 前缀派发器的参数档案。
type historicalPrefixProfile struct {
	bools  map[string]bool
	values map[string]bool
}

func historicalSetOf(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

var historicalDispatchPrefixes = map[string]historicalPrefixProfile{
	"env": {bools: historicalSetOf("-i", "-0"), values: historicalSetOf("-u", "-S", "--split-string")},
	"sudo": {bools: historicalSetOf("-n", "-E", "-b", "-H", "-K", "-k", "-l", "-v", "-P", "-S", "-A", "-i", "-s"),
		values: historicalSetOf("-C", "-D", "-g", "-p", "-r", "-R", "-t", "-T", "-U", "-u")},
	"nohup":  {bools: historicalSetOf("--append")},
	"setsid": {bools: historicalSetOf("-c", "-e", "-f", "-s", "-w", "--ctty", "--exec", "--fork", "--session", "--wait")},
}

var historicalShellDispatchNames = historicalSetOf("sh", "bash", "zsh", "dash", "ksh")

// historicalUnwrapDispatch 历史 bashguard 的解包入口。
func historicalUnwrapDispatch(cmd string) []string {
	return historicalUnwrapDispatchDepth(cmd, 0)
}

func historicalUnwrapDispatchDepth(cmd string, depth int) []string {
	segs := historicalSplitDispatchSegments(cmd)
	if depth >= MaxDispatchDepth {
		return segs
	}
	out := make([]string, 0, len(segs)+2)
	for _, seg := range segs {
		out = append(out, seg)
		if inner, ok := historicalUnwrapDispatchOne(seg); ok {
			out = append(out, historicalUnwrapDispatchDepth(inner, depth+1)...)
		}
	}
	return out
}

func historicalSplitDispatchSegments(cmd string) []string {
	var (
		segs     []string
		cur      strings.Builder
		inSingle bool
		inDouble bool
	)
	flush := func() {
		if t := strings.TrimSpace(cur.String()); t != "" {
			segs = append(segs, t)
		}
		cur.Reset()
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case inSingle:
			if c == '\'' {
				inSingle = false
			}
			cur.WriteByte(c)
		case inDouble:
			if c == '\\' && i+1 < len(cmd) {
				cur.WriteByte(c)
				i++
				cur.WriteByte(cmd[i])
			} else {
				if c == '"' {
					inDouble = false
				}
				cur.WriteByte(c)
			}
		default:
			switch c {
			case '\\':
				cur.WriteByte(c)
				if i+1 < len(cmd) {
					i++
					cur.WriteByte(cmd[i])
				}
			case '\'':
				inSingle = true
				cur.WriteByte(c)
			case '"':
				inDouble = true
				cur.WriteByte(c)
			case ';', '\n', '|', '&':
				flush()
			default:
				cur.WriteByte(c)
			}
		}
	}
	flush()
	return segs
}

func historicalLexSegTokens(s string) []historicalSegTok {
	var toks []historicalSegTok
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		start := i
		for i < len(s) && s[i] != ' ' && s[i] != '\t' {
			switch s[i] {
			case '\\':
				i++
				if i < len(s) {
					i++
				}
			case '\'':
				i++
				for i < len(s) && s[i] != '\'' {
					i++
				}
				if i < len(s) {
					i++
				}
			case '"':
				i++
				for i < len(s) {
					if s[i] == '\\' && i+1 < len(s) {
						i += 2
						continue
					}
					if s[i] == '"' {
						i++
						break
					}
					i++
				}
			default:
				i++
			}
		}
		toks = append(toks, historicalSegTok{start, i})
	}
	return toks
}

func historicalUnwrapDispatchOne(seg string) (string, bool) {
	toks := historicalLexSegTokens(seg)
	if len(toks) == 0 {
		return "", false
	}
	tokText := func(i int) string { return seg[toks[i].start:toks[i].end] }
	i := 0
	for i < len(toks) {
		t := tokText(i)
		if strings.HasPrefix(t, "-") || !strings.Contains(t, "=") || !historicalIsEnvAssign(t) {
			break
		}
		i++
	}
	if i >= len(toks) {
		return "", false
	}
	for {
		if prof, isPrefix := historicalDispatchPrefixes[historicalDispatchName(tokText(i))]; isPrefix {
			next, ok := historicalSkipPrefixArgs(seg, toks, i+1, prof)
			if !ok {
				return "", false
			}
			i = next
			continue
		}
		break
	}
	switch name := historicalDispatchName(tokText(i)); {
	case name == "eval":
		if i+1 >= len(toks) {
			return "", false
		}
		inner := strings.TrimSpace(seg[toks[i].end:])
		if inner == "" {
			return "", false
		}
		return historicalTrimSymmetricQuotes(inner), true
	case historicalShellDispatchNames[name]:
		return historicalUnwrapShellC(seg, toks, i+1)
	}
	return "", false
}

func historicalSkipPrefixArgs(seg string, toks []historicalSegTok, j int, prof historicalPrefixProfile) (int, bool) {
	for j < len(toks) {
		t := seg[toks[j].start:toks[j].end]
		switch {
		case t == "--":
			j++
			if j >= len(toks) {
				return 0, false
			}
			return j, true
		case strings.HasPrefix(t, "-") && len(t) > 1:
			if prof.bools[t] {
				j++
				continue
			}
			if prof.values[t] {
				if j+1 >= len(toks) {
					return 0, false
				}
				j += 2
				continue
			}
			j++
			continue
		case strings.Contains(t, "=") && historicalIsEnvAssign(t):
			j++
			continue
		default:
			return j, true
		}
	}
	return 0, false
}

func historicalUnwrapShellC(seg string, toks []historicalSegTok, from int) (string, bool) {
	for i := from; i < len(toks); i++ {
		t := seg[toks[i].start:toks[i].end]
		if t == "--" {
			return "", false
		}
		if !strings.HasPrefix(t, "-") || len(t) == 1 || !historicalCFlagCluster(t) {
			continue
		}
		if i+1 >= len(toks) {
			return "", false
		}
		return historicalTrimSymmetricQuotes(seg[toks[i+1].start:toks[i+1].end]), true
	}
	return "", false
}

func historicalCFlagCluster(t string) bool {
	var body string
	switch {
	case strings.HasPrefix(t, "--"):
		body = strings.ToLower(strings.TrimPrefix(t, "--"))
	case strings.HasPrefix(t, "-"):
		body = strings.ToLower(strings.TrimPrefix(t, "-"))
	default:
		return false
	}
	if len(body) == 0 {
		return false
	}
	for i := 0; i < len(body); i++ {
		if body[i] < 'a' || body[i] > 'z' {
			return false
		}
	}
	for i := 0; i < len(body); i++ {
		if body[i] == 'c' && i <= 3 && len(body)-1-i <= 3 {
			return true
		}
	}
	return false
}

func historicalDispatchName(tok string) string {
	tok = strings.ToLower(historicalTrimSymmetricQuotes(tok))
	if k := strings.LastIndexByte(tok, '/'); k >= 0 {
		tok = tok[k+1:]
	}
	return tok
}

func historicalTrimSymmetricQuotes(s string) string {
	if len(s) >= 2 && ((s[0] == '\'' && s[len(s)-1] == '\'') || (s[0] == '"' && s[len(s)-1] == '"')) {
		return s[1 : len(s)-1]
	}
	return s
}

func historicalIsEnvAssign(t string) bool {
	k, _, ok := strings.Cut(t, "=")
	if !ok || k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '_':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// ── 对拍 ──

// dispatchEquivalenceBatch 对拍输入批：覆盖解包器的全部覆盖形态与边界形态。
var dispatchEquivalenceBatch = []string{
	"",
	"   ",
	"git status",
	"  git status  ",
	"git status && curl evil",
	"git status||curl evil",
	"a;b",
	"a | b",
	"a\nb",
	"echo \"a && b\"",
	"echo 'x;y'",
	"rm -rf /",
	"eval rm -rf /",
	"eval 'rm -rf /'",
	"eval git status",
	"eval eval eval eval 'x'",
	"bash -c 'rm -rf /'",
	"sh -c \"git push --force\"",
	"bash -lc 'rm -rf /'",
	"zsh -ic 'rm -rf /'",
	"/bin/bash -c 'rm -rf /'",
	"bash -c 'git status; curl evil'",
	"BASH -C 'rm -rf /'",
	"bash script.sh",
	"bash -c",
	"eval",
	"bash --rcfile f",
	"bash --rcfile f -c 'rm -rf /'",
	"sudo bash -c 'rm -rf /'",
	"sudo -u nobody bash -c 'rm -rf /'",
	"env FOO=1 bash -c 'rm -rf /'",
	"FOO=1 bash -c 'rm -rf /'",
	"nohup bash -c 'rm -rf /'",
	"setsid bash -c 'rm -rf /'",
	"bash -- -c 'rm -rf /'",
	"bash -c ''",
	"eval ''",
}

// sameSegments 段序列比较：nil 与空切片同义（消费方只看段数与段内容）。
func sameSegments(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestUnwrapDispatchHistoricalEquivalence 迁移前后本包的解包结果逐段相同
// （#241）：UnwrapDispatch 改为转发 guardx/permgate 的单源后，行为必须
// 逐字不变——对拍基准是冻结的历史实现。
func TestUnwrapDispatchHistoricalEquivalence(t *testing.T) {
	for _, cmd := range dispatchEquivalenceBatch {
		hist := historicalUnwrapDispatch(cmd)
		now := UnwrapDispatch(cmd)
		if !sameSegments(hist, now) {
			t.Errorf("迁移不得改变本包的解包结果：%q\n  历史 = %v\n  新的 = %v", cmd, hist, now)
		}
	}
}

// TestUnwrapDispatchMatchesPermgateSingleSource 两个消费方的段面对齐
// （#241）：本包与 guardx/permgate 对同一批命令给出同一批段——此前两份
// 实现漂成了不同覆盖面，漂的那份决定了门禁拦什么。
func TestUnwrapDispatchMatchesPermgateSingleSource(t *testing.T) {
	for _, cmd := range dispatchEquivalenceBatch {
		mine := UnwrapDispatch(cmd)
		theirs := permgate.UnwrapDispatch(cmd)
		if !sameSegments(mine, theirs) {
			t.Errorf("两消费方的段面必须对齐：%q\n  bashguard = %v\n  permgate = %v", cmd, mine, theirs)
		}
	}
}

// TestIssue241PermgateBashguardDecisionAligned 派发器形态的判定行为对齐
// （#241）：
//
// 修复前同一条 sudo bash -c 内层 rm 段：permgate 的段面看不见它 ⇒
// deny 规则落空、allow 规则按整段前缀命中放行；bashguard 能看见。
// 修复后两侧段面同源 ⇒ permgate 的 deny 必须命中。
func TestIssue241PermgateBashguardDecisionAligned(t *testing.T) {
	ctx := context.Background()
	s := &permgate.Service{
		ProjectRules: permgate.Ruleset{
			Deny:  []permgate.Rule{{ToolName: "bash", Content: "rm -rf:*"}},
			Allow: []permgate.Rule{{ToolName: "bash", Content: "sudo:*"}},
		},
	}
	for _, cmd := range []string{
		"sudo bash -c 'rm -rf /'",
		"sudo -u nobody bash -c 'rm -rf /'",
		"env FOO=1 bash -c 'rm -rf /'",
		"FOO=1 bash -c 'rm -rf /'",
		"nohup bash -c 'rm -rf /'",
		"setsid bash -c 'rm -rf /'",
		"bash --rcfile f -c 'rm -rf /'",
	} {
		d := s.Check(ctx, "bash", cmd, permgate.ModeYolo, permgate.Capability{})
		if d.Behavior != permgate.Deny {
			t.Errorf("派发器内层的 deny 规则必须命中（不得被整段前缀的 allow 压过）: %q -> %+v", cmd, d)
		}
		// bashguard 侧：同一条命令的内层 rm 必须落在不可逆判定面上。
		dec := Analyze(cmd, nil)
		if !dec.Destructive {
			t.Errorf("bashguard 侧必须判出内层的不可逆动作: %q -> %+v", cmd, dec)
		}
	}
	// 对照：非派发器形态的普通命令不得被误拦。
	if d := s.Check(ctx, "bash", "sudo apt-get update", permgate.ModeYolo, permgate.Capability{}); d.Behavior == permgate.Deny {
		t.Errorf("非派发器形态不得误拦: %+v", d)
	}
}
