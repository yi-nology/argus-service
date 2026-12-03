// service_auth_bruteforce.go —— 客户端元信息（IP/UA）上下文注入与登录防爆破锁定守卫。
package service

import (
	"context"
	"strings"
	"sync"
	"time"
)

// ClientMeta 请求来源元信息（供登录防爆破与企业审计日志消费）。
type ClientMeta struct {
	IP        string
	UserAgent string
}

type clientMetaKey struct{}

// ContextWithClientMeta 注入客户端 IP 与 User-Agent。
func ContextWithClientMeta(ctx context.Context, m ClientMeta) context.Context {
	return context.WithValue(ctx, clientMetaKey{}, m)
}

// ClientMetaFromContext 提取客户端元信息（缺失返回零值）。
func ClientMetaFromContext(ctx context.Context) ClientMeta {
	if ctx == nil {
		return ClientMeta{}
	}
	m, _ := ctx.Value(clientMetaKey{}).(ClientMeta)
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
type loginBruteGuard struct {
	mu      sync.Mutex
	nowFn   func() time.Time
	records map[string]*loginFailureState
}

func newLoginBruteGuard(nowFn func() time.Time) *loginBruteGuard {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &loginBruteGuard{
		nowFn:   nowFn,
		records: map[string]*loginFailureState{},
	}
}

func (g *loginBruteGuard) now() time.Time {
	if g.nowFn != nil {
		return g.nowFn()
	}
	return time.Now()
}

func (g *loginBruteGuard) checkLocked(keys ...string) (locked bool, retryAfter time.Duration) {
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, k := range keys {
		if k == "" {
			continue
		}
		st, ok := g.records[k]
		if !ok {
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

func (g *loginBruteGuard) recordFailure(keys ...string) (newlyLocked bool) {
	now := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.records) >= loginGuardMaxKeys {
		g.evictExpiredLocked(now)
	}
	for _, k := range keys {
		if k == "" {
			continue
		}
		st := g.records[k]
		if st == nil || now.Sub(st.firstAt) > loginFailureWindow || (!st.lockedUntil.IsZero() && !now.Before(st.lockedUntil)) {
			st = &loginFailureState{firstAt: now}
			g.records[k] = st
		}
		st.failures++
		if st.failures >= loginMaxFailures {
			st.lockedUntil = now.Add(loginLockDuration)
			newlyLocked = true
		}
	}
	return newlyLocked
}

func (g *loginBruteGuard) recordSuccess(keys ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, k := range keys {
		if k != "" {
			delete(g.records, k)
		}
	}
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

func loginBruteOf(s *Service) *loginBruteGuard {
	s.loginGuardMu.Lock()
	defer s.loginGuardMu.Unlock()
	if s.loginGuard == nil {
		s.loginGuard = newLoginBruteGuard(nil)
	}
	return s.loginGuard
}
