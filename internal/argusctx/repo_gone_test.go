package argusctx

// IsRepoGone 判定面回归：SDK 的 ErrNotFound 哨兵链与 404 status 都要命中；
// 403/5xx/网络错误不命中（权限/故障形态必须保持逐轮可见——轮询三振降噪
// 只吃「仓库不存在」这一类）。

import (
	"errors"
	"fmt"
	"testing"

	"github.com/yi-nology/go-git-platform/provider"
)

func TestIsRepoGone(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"sentinel", provider.ErrNotFound, true},
		{"wrapped sentinel", fmt.Errorf("list: %w", provider.ErrNotFound), true},
		{"provider 404", &provider.ProviderError{Op: "ListCRs", StatusCode: 404}, true},
		{"provider 403", &provider.ProviderError{Op: "ListCRs", StatusCode: 403}, false},
		{"provider 500", &provider.ProviderError{Op: "ListCRs", StatusCode: 500}, false},
		{"plain error", errors.New("dial tcp: timeout"), false},
	}
	for _, c := range cases {
		if got := IsRepoGone(c.err); got != c.want {
			t.Errorf("%s: IsRepoGone = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestIsRepoMoved GitLab 仓库迁移旧路径形态（405 moved projects / 301 moved
// permanently）可识别；普通 405/404 或无关错误不得误判。
func TestIsRepoMoved(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"provider 405 moved", &provider.ProviderError{Op: "UpdateWebhook", StatusCode: 405,
			Cause: errors.New("Non GET methods are not allowed for moved projects")}, true},
		{"provider 301 moved", &provider.ProviderError{Op: "GetProject", StatusCode: 301,
			Cause: errors.New("resource moved permanently")}, true},
		{"provider 405 generic", &provider.ProviderError{Op: "UpdateWebhook", StatusCode: 405,
			Cause: errors.New("method not allowed")}, false},
		{"provider 404", &provider.ProviderError{Op: "UpdateWebhook", StatusCode: 404,
			Cause: errors.New("moved project")}, false},
		{"plain moved text", errors.New("gitlab: 405 Non GET methods are not allowed for moved projects"), true},
		{"plain other", errors.New("dial tcp: timeout"), false},
	}
	for _, c := range cases {
		if got := IsRepoMoved(c.err); got != c.want {
			t.Errorf("%s: IsRepoMoved = %v, want %v", c.name, got, c.want)
		}
	}
}
