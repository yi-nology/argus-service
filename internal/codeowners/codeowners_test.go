package codeowners

import (
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	rules := Parse(`
# 注释行
*.go    @alice @backend-team

/src/   @root-owner
docs/    @docs
unparsable-line
`)
	if len(rules) != 3 {
		t.Fatalf("应 3 条规则，got %d: %+v", len(rules), rules)
	}
	if rules[0].Pattern != "*.go" || !reflect.DeepEqual(rules[0].Owners, []string{"@alice", "@backend-team"}) {
		t.Fatalf("规则 0 不符: %+v", rules[0])
	}
	if rules[1].Pattern != "/src/" {
		t.Fatalf("规则 1 pattern 不符: %q", rules[1].Pattern)
	}
}

func TestOwnersForLastMatchWins(t *testing.T) {
	rules := Parse(`
*           @default
/src/       @src-team
src/core/   @core-team
`)
	// 最后匹配行胜出：src/core/x.go 命中 src/core/ 而非 src/ 或 *。
	got := OwnersFor(rules, []string{"src/core/engine.go"})
	if !reflect.DeepEqual(got, []string{"@core-team"}) {
		t.Fatalf("last-match-wins 失败: %v", got)
	}
	// 无更具体声明 → /src/ 行。
	got = OwnersFor(rules, []string{"src/api/handler.go"})
	if !reflect.DeepEqual(got, []string{"@src-team"}) {
		t.Fatalf("/src/ 匹配失败: %v", got)
	}
	// 根级通配只匹配单段（git 语义：*.go 不跨目录）。
	got = OwnersFor(rules, []string{"main.go"})
	if !reflect.DeepEqual(got, []string{"@default"}) {
		t.Fatalf("*.go 根级匹配失败: %v", got)
	}
}

func TestOwnersForMultiPathUnion(t *testing.T) {
	rules := Parse(`
*.go        @go-team
**/*.md     @docs-team
`)
	got := OwnersFor(rules, []string{"a.go", "b/c.md", "d.go"})
	if !reflect.DeepEqual(got, []string{"@go-team", "@docs-team"}) {
		t.Fatalf("多路径并集失败: %v", got)
	}
	// git 语义：`*.md` 只匹配根级——深层 md 不命中。
	if got := OwnersFor(Parse("*.md @root"), []string{"docs/x.md"}); got != nil {
		t.Fatalf("根级通配不应跨目录: %v", got)
	}
}

func TestOwnersForDoubleStar(t *testing.T) {
	rules := Parse(`
**/*.gen.go  @gen-team
`)
	got := OwnersFor(rules, []string{"deep/nested/x.gen.go", "root.gen.go", "x.go"})
	if !reflect.DeepEqual(got, []string{"@gen-team"}) {
		t.Fatalf("**/*.gen.go 匹配失败: %v", got)
	}
}

func TestOwnersForNoMatch(t *testing.T) {
	if got := OwnersFor(Parse("*.go @a"), []string{"README.md"}); got != nil {
		t.Fatalf("无命中应 nil，got %v", got)
	}
}
