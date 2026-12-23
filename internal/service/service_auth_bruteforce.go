// service_auth_bruteforce.go —— 客户端元信息（IP/UA）上下文注入与登录防爆破锁定守卫。
package service

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/oekit/pkg/ctxscope"

	"github.com/yi-nology/argus/internal/storage"
)

// ClientMeta 请求来源元信息（供登录防爆破与企业审计日志消费）。
type ClientMeta struct {
	IP        string
	UserAgent string
}

var clientMetaKey = ctxscope.NewKey[ClientMeta]("argus/service.client_meta")

// ContextWithClientMeta 注入客户端 IP 与 User-Agent。
func ContextWithClientMeta(ctx context.Context, m ClientMeta) context.Context {
	return ctxscope.With(ctx, clientMetaKey, m)
}

// ClientMetaFromContext 提取客户端元信息（缺失返回零值）。
func ClientMetaFromContext(ctx context.Context) ClientMeta {
	if ctx == nil {
		return ClientMeta{}
	}
	m, _ := ctxscope.From(ctx, clientMetaKey)
	return m
}

const (
	loginMaxFailures   = 5
	loginFailureWindow = 15 * time.Minute
	loginLockDuration  = 15 * time.Minute
	loginGuardMaxKeys  = 4096
)

type loginFailureState struct {
	failures    int
	firstAt     time.Time
	lockedUntil time.Time
}

// loginBruteGuard 登录防暴力破解守卫（按 tenant:username 与客户端 IP 双维度滑窗锁定）。
//
// 双形态（#143）：auth != nil 时态落库（login_guards 表）——多副本共享、重启
// 不解封；auth == nil 时纯进程内 map（单测/单副本快路）。
type loginBruteGuard struct {
	mu      sync.Mutex
	nowFn   func() time.Time
	records map[string]*loginFailureState
	auth    storageAuthGuard // 登录防爆破共享态存取（nil=纯内存）
	purgeN  int
}

// storageAuthGuard 与 storage.AuthStore 的最小对接面（service 不整包依赖注入测试替身）。
type storageAuthGuard interface {
	GetLoginGuard(ctx context.Context, key string) (*storage.LoginGuard, error)
	SaveLoginGuard(ctx context.Context, row *storage.LoginGuard) error
	DeleteLoginGuard(ctx context.Context, key string) error
	PurgeLoginGuards(ctx context.Context, olderThan time.Time) (int64, error)
}

func newLoginBruteGuard(nowFn func() time.Time) *loginBruteGuard {
	return newLoginBruteGuardWithStore(nowFn, nil)
}

// newLoginBruteGuardWithStore 带共享态后端的守卫（auth 非 nil = 多副本一致）。
func newLoginBruteGuardWithStore(nowFn func() time.Time, auth storageAuthGuard) *loginBruteGuard {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &loginBruteGuard{
		nowFn:   nowFn,
		records: map[string]*loginFailureState{},
		auth:    auth,
	}
}

func (g *loginBruteGuard) now() time.Time {
	if g.nowFn != nil {
		return g.nowFn()
	}
	return time.Now()
}

func (g *loginBruteGuard) checkLocked(ctx context.Context, keys ...string) (locked bool, retryAfter time.Duration) {
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, k := range keys {
		if k == "" {
			continue
		}
		st := g.loadLocked(ctx, k)
		if st == nil {
			continue
		}
		if now.Before(st.lockedUntil) {
			rem := st.lockedUntil.Sub(now)
			if rem > retryAfter {
				retryAfter = rem
			}
			locked = true
		}
	}
	return locked, retryAfter
}

func (g *loginBruteGuard) recordFailure(ctx context.Context, keys ...string) (newlyLocked bool) {
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.auth == nil && len(g.records) >= loginGuardMaxKeys {
		g.evictExpiredLocked(now)
	}
	for _, k := range keys {
		if k == "" {
			continue
		}
		st := g.loadLocked(ctx, k)
		if st == nil || now.Sub(st.firstAt) > loginFailureWindow || (!st.lockedUntil.IsZero() && !now.Before(st.lockedUntil)) {
			st = &loginFailureState{firstAt: now}
		}
		st.failures++
		if st.failures >= loginMaxFailures {
			st.lockedUntil = now.Add(loginLockDuration)
			newlyLocked = true
		}
		g.saveLocked(ctx, k, st)
	}
	// 机会式清孤儿行（防表膨胀；纯内存模式靠 evictExpiredLocked）。
	if g.auth != nil {
		g.purgeN++
		if g.purgeN%64 == 0 {
			_, _ = g.auth.PurgeLoginGuards(ctx, now.Add(-24*time.Hour))
		}
	}
	return newlyLocked
}

func (g *loginBruteGuard) recordSuccess(ctx context.Context, keys ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, k := range keys {
		if k == "" {
			continue
		}
		if g.auth != nil {
			_ = g.auth.DeleteLoginGuard(ctx, k)
			continue
		}
		delete(g.records, k)
	}
}

// loadLocked 读单 key 态（store 或内存；store 读失败降级空态=不误锁）。
func (g *loginBruteGuard) loadLocked(ctx context.Context, k string) *loginFailureState {
	if g.auth == nil {
		return g.records[k]
	}
	row, err := g.auth.GetLoginGuard(ctx, k)
	if err != nil || row == nil {
		return nil
	}
	return &loginFailureState{failures: row.Failures, firstAt: row.FirstAt, lockedUntil: row.LockedUntil}
}

// saveLocked 写单 key 态（store 或内存；store 写失败仅告警语义——宁可少锁不可误锁）。
func (g *loginBruteGuard) saveLocked(ctx context.Context, k string, st *loginFailureState) {
	if g.auth == nil {
		g.records[k] = st
		return
	}
	_ = g.auth.SaveLoginGuard(ctx, &storage.LoginGuard{
		Key: k, Failures: st.failures, FirstAt: st.firstAt, LockedUntil: st.lockedUntil,
	})
}

func (g *loginBruteGuard) evictExpiredLocked(now time.Time) {
	for k, st := range g.records {
		if now.Sub(st.firstAt) > loginFailureWindow && !now.Before(st.lockedUntil) {
			delete(g.records, k)
		}
	}
}

func loginGuardKeys(tenantID, username, ip string) []string {
	var keys []string
	if u := strings.ToLower(strings.TrimSpace(username)); u != "" {
		keys = append(keys, "u:"+tenantID+":"+u)
	}
	if ip = strings.TrimSpace(ip); ip != "" {
		keys = append(keys, "ip:"+ip)
	}
	return keys
}

// loginBruteOf 装配守卫：带 Store 时共享态落库（#143 多副本一致），否则纯内存。
func loginBruteOf(s *Service) *loginBruteGuard {
	s.loginGuardMu.Lock()
	defer s.loginGuardMu.Unlock()
	if s.loginGuard == nil {
		var auth storageAuthGuard
		if s.Store != nil {
			auth = s.Store.Auths()
		}
		s.loginGuard = newLoginBruteGuardWithStore(nil, auth)
	}
	return s.loginGuard
}
