// repo_map_internal_test.go —— /repos/map 非法 owner/repo 的 HTTP 状态映射回归：
// 路径字符集/穿越拒绝属客户端参数错误（400），不得再误报上游故障 502。

package argus

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/service"
	"github.com/yi-nology/argus/internal/storage"
)

func TestRepoMapInvalidNameReturnsBadRequest(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "repomap_handler.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := &service.Service{
		Store: st,
		Cfg: &config.Config{Platforms: map[string]config.PlatformConfig{
			"gitea": {Token: "tk"},
		}},
		Log: logx.Nop(),
	}
	old := Svc
	SetService(svc)
	t.Cleanup(func() { SetService(old) })

	h := server.New()
	h.GET("/repos/map", RepoMap)

	cases := []string{
		"/repos/map",
		"/repos/map?platform=gitea&owner=acme",
		"/repos/map?platform=gitea&owner=acme&repo=bad..name&format=json",
		"/repos/map?platform=gitea&owner=acme&repo=bad%3Cscript%3E&format=json",
		"/repos/map?platform=gitea&owner=..&repo=name",
	}
	for _, path := range cases {
		w := ut.PerformRequest(h.Engine, "GET", path, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s 状态码=%d，期望 400，body=%s", path, w.Code, w.Body.String())
		}
	}
}
