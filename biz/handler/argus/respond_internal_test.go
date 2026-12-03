// respond_internal_test.go —— reply 错误文案透出（v8.7.2）：服务层
// map{"error": ...}/error 载荷优先于泛化 failMsg，保持既有 fallback。
// 续：normalizeFpAlias 双名兼容（深测 P4）与 warnUnknownBodyKeys（深测 P1）。
package argus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/hlog"
)

func TestErrDetail(t *testing.T) {
	cases := []struct {
		name string
		resp any
		want string
	}{
		{"map_error", map[string]any{"error": "platform 未在部署装配"}, "platform 未在部署装配"},
		{"map_no_error", map[string]any{"tickets": []any{}}, "fallback"},
		{"map_error_not_string", map[string]any{"error": 42}, "fallback"},
		{"map_error_empty", map[string]any{"error": ""}, "fallback"},
		{"error_value", errors.New("仓库不在 token 仓库约束范围内"), "仓库不在 token 仓库约束范围内"},
		{"nil_error", error(nil), "fallback"},
		{"nil_resp", nil, "fallback"},
		{"other_type", "oops", "fallback"},
	}
	for _, tc := range cases {
		if got := errDetail(tc.resp, "fallback"); got != tc.want {
			t.Errorf("%s: errDetail = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestNormalizeFpAlias(t *testing.T) {
	// body 只有 fingerprint（规范名）→ 回填 fp，旧绑定器可解析。
	c := app.NewContext(0)
	c.Request.SetBody([]byte(`{"platform":"gitea","fingerprint":"abc123"}`))
	normalizeFpAlias(c)
	var m map[string]any
	if err := json.Unmarshal(c.Request.Body(), &m); err != nil {
		t.Fatal(err)
	}
	if m["fp"] != "abc123" || m["fingerprint"] != "abc123" {
		t.Fatalf("body alias: got %v", m)
	}

	// body 已有 fp（历史名）→ 不覆盖。
	c2 := app.NewContext(0)
	c2.Request.SetBody([]byte(`{"fp":"keep-old","fingerprint":"other"}`))
	normalizeFpAlias(c2)
	_ = json.Unmarshal(c2.Request.Body(), &m)
	if m["fp"] != "keep-old" {
		t.Fatalf("existing fp must win: got %v", m)
	}

	// query 通道同样认 fingerprint。
	c3 := app.NewContext(0)
	c3.QueryArgs().Set("fingerprint", "q-fp")
	normalizeFpAlias(c3)
	if got := c3.Query("fp"); got != "q-fp" {
		t.Fatalf("query alias: fp=%q", got)
	}
}

func TestWarnUnknownBodyKeys(t *testing.T) {
	var buf bytes.Buffer
	hlog.SetOutput(&buf)
	defer hlog.SetOutput(os.Stderr)

	// 全未知键 → WARN 留痕（dry_run 被旧服务端静默吞掉的可追责面）。
	c := app.NewContext(0)
	c.Request.SetBody([]byte(`{"kind":1,"dry_run":true}`))
	warnUnknownBodyKeys(context.Background(), c, "kind", "platform")
	out := buf.String()
	if !strings.Contains(out, "unknown_body_keys") || !strings.Contains(out, "dry_run") {
		t.Fatalf("want WARN with dry_run, got %q", out)
	}

	// 全已知键 → 无输出。
	buf.Reset()
	warnUnknownBodyKeys(context.Background(), c, "kind", "dry_run")
	if buf.Len() != 0 {
		t.Fatalf("known keys must stay silent, got %q", buf.String())
	}
}
