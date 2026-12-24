package config

import "testing"

// TestParseAPITokens_RepoScope token:scope@repo-pattern 解析（v3.135.0）：
// 带 @ 的条目携带仓库约束；无 @ 保持原语义。
func TestParseAPITokens_RepoScope(t *testing.T) {
	toks := ParseAPITokens("abc:ci@gitlab:obs/*,def:read,ghi:admin@github:acme/app")
	if len(toks) != 3 {
		t.Fatalf("解析条数 = %d, want 3: %+v", len(toks), toks)
	}
	if toks[0].Token != "abc" || toks[0].Scope != "ci" || toks[0].Repos != "gitlab:obs/*" {
		t.Errorf("带 pattern 条目解析错: %+v", toks[0])
	}
	if toks[1].Repos != "" {
		t.Errorf("无 pattern 条目 Repos 应空: %+v", toks[1])
	}
	if toks[2].Repos != "github:acme/app" {
		t.Errorf("精确 pattern 解析错: %+v", toks[2])
	}
	// @ 后为空 = 坏条目跳过
	if got := ParseAPITokens("abc:ci@"); len(got) != 0 {
		t.Errorf("空 pattern 应跳过: %+v", got)
	}
}

// TestParseAPITokens_Expiry 过期时间解析（v3.136.0）：#YYYY-MM-DD（当日截止）/
// RFC3339/坏格式条目跳过。
func TestParseAPITokens_Expiry(t *testing.T) {
	toks := ParseAPITokens("a:ci#2099-01-01,b:read@github:o/r#2099-06-01T12:00:00Z,c:admin#notadate")
	if len(toks) != 2 {
		t.Fatalf("坏格式应跳过: %+v", toks)
	}
	if toks[0].Expires.IsZero() || toks[0].Expires.Year() != 2099 {
		t.Errorf("日期解析错: %+v", toks[0].Expires)
	}
	if toks[1].Repos != "github:o/r" || toks[1].Expires.IsZero() {
		t.Errorf("@+# 组合解析错: %+v", toks[1])
	}
}

// TestParseAPITokens_Tenant 租户声明解析（#103）：!tenant 段（!@# 序固定：
// !租户 @仓库 #过期）；空 ! 值坏条目跳过；无 ! 段 Tenant 空（default 归一在
// tenant.NewContext，存量条目零变化）。
func TestParseAPITokens_Tenant(t *testing.T) {
	toks := ParseAPITokens("a:ci!tenant-a,b:read@github:o/r!tenant-b,c:admin!t-x#2099-01-01,d:read!")
	if len(toks) != 3 {
		t.Fatalf("空 ! 值坏条目应跳过: %+v", toks)
	}
	if toks[0].Tenant != "tenant-a" || toks[0].Scope != "ci" || toks[0].Repos != "" {
		t.Errorf("纯租户条目解析错: %+v", toks[0])
	}
	if toks[1].Tenant != "tenant-b" || toks[1].Repos != "github:o/r" {
		t.Errorf("@+! 组合解析错: %+v", toks[1])
	}
	if toks[2].Tenant != "t-x" || toks[2].Expires.IsZero() {
		t.Errorf("!+# 组合解析错: %+v", toks[2])
	}
	// 无 ! 段 → Tenant 空（BearerMiddleware 归一 default）。
	plain := ParseAPITokens("z:read")
	if len(plain) != 1 || plain[0].Tenant != "" {
		t.Errorf("无 ! 段 Tenant 应空: %+v", plain)
	}
}

// TestParseAPITokens_DocOrder 文档顺序 token:scope!tenant@repo#expires 必须解析出
// 租户与仓库约束（#313）：旧实现先切 ! 会把 @repo 吞进 tenant 并静默丢失仓库约束。
func TestParseAPITokens_DocOrder(t *testing.T) {
	toks := ParseAPITokens("tok:ci!tenant-a@github:org/repo,other:read!tenant-b@gitlab:obs/*#2099-01-01")
	if len(toks) != 2 {
		t.Fatalf("解析条数 = %d, want 2: %+v", len(toks), toks)
	}
	if toks[0].Scope != "ci" || toks[0].Tenant != "tenant-a" || toks[0].Repos != "github:org/repo" {
		t.Errorf("!tenant@repo 文档顺序解析错: %+v", toks[0])
	}
	if toks[1].Tenant != "tenant-b" || toks[1].Repos != "gitlab:obs/*" || toks[1].Expires.IsZero() {
		t.Errorf("!tenant@repo#expires 解析错: %+v", toks[1])
	}
	// 既有兼容顺序 @repo!tenant 继续可用。
	legacy := ParseAPITokens("b:read@github:o/r!tenant-b")
	if len(legacy) != 1 || legacy[0].Repos != "github:o/r" || legacy[0].Tenant != "tenant-b" {
		t.Errorf("兼容顺序 @repo!tenant 解析错: %+v", legacy)
	}
	// 残留分隔符（重复 !/@ 段）必须整条拒绝，而不是把脏值塞进 tenant/repos。
	for _, bad := range []string{
		"a:ci!t1!t2",
		"b:ci!t@github:o/r@github:o/r",
		"c:ci@github:o/r!t1!t2",
		"d:ci@github:o/r@github:o/r",
	} {
		if got := ParseAPITokens(bad); len(got) != 0 {
			t.Errorf("非法条目 %q 应拒绝: %+v", bad, got)
		}
	}
}

// TestNormalizeCompletenessPolicyDefaultDemote v6.3.0 契约：缺省与未知值
// 一律 demote（合并门禁 fail-closed）；显式 annotate 才回退旧行为。
// 回归锚：缺省翻转当时只改了 normalize，envStr 默认值漏改过一次。
func TestNormalizeCompletenessPolicyDefaultDemote(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "demote"},
		{"demote", "demote"},
		{"annotate", "annotate"},
		{"DEMOTE", "demote"},
		{" annotate ", "annotate"},
		{"garbage", "demote"},
	}
	for _, tc := range cases {
		if got := normalizeCompletenessPolicy(tc.in); got != tc.want {
			t.Errorf("normalizeCompletenessPolicy(%q)=%q want %q", tc.in, got, tc.want)
		}
	}
}
