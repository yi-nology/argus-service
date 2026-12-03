package runner

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestEnsureWorkcopyWithRetry_TransientRecovers(t *testing.T) {
	orig := workcopyRetryBase
	workcopyRetryBase = time.Millisecond
	t.Cleanup(func() { workcopyRetryBase = orig })

	calls := 0
	dir, err := ensureWorkcopyWithRetry(context.Background(), nil, "codesearch", func(context.Context) (string, error) {
		calls++
		if calls < 3 {
			return "", errors.New("procx: git 执行失败: error: RPC failed; HTTP 500 curl 22")
		}
		return "/tmp/wc-ok", nil
	})
	if err != nil || dir != "/tmp/wc-ok" || calls != 3 {
		t.Fatalf("瞬时 HTTP 500 应重试成功: dir=%q err=%v calls=%d", dir, err, calls)
	}
}

func TestEnsureWorkcopyWithRetry_NonTransientNoRetry(t *testing.T) {
	orig := workcopyRetryBase
	workcopyRetryBase = time.Millisecond
	t.Cleanup(func() { workcopyRetryBase = orig })

	calls := 0
	_, err := ensureWorkcopyWithRetry(context.Background(), nil, "impactview", func(context.Context) (string, error) {
		calls++
		return "", errors.New("Authentication failed for repo (HTTP 401)")
	})
	if err == nil || calls != 1 {
		t.Fatalf("非瞬时错误不应重试: err=%v calls=%d", err, calls)
	}
}
