// pprof.go —— 按需性能剖析端点（D1）。
//
// 线上 CPU/堆/goroutine 泄漏此前只能靠读日志猜。这里开一个**独立监听**的
// pprof 端口，与业务 HTTP 面彻底分离：
//   - 默认关闭（ARGUS_PPROF_ADDR 为空即不监听），不给默认攻击面；
//   - 只听显式给的地址，文档建议 loopback / 内网；
//   - 可选 ARGUS_PPROF_TOKEN 走 Bearer（与 /metrics 的 ARGUS_METRICS_AUTH
//     同姿态：部署侧按暴露面自行加严）。
//
// 不挂进主路由的理由：pprof 的 Handler 是 net/http 形态，硬塞进 Hertz 要做
// 适配；且挂在业务端口上会把鉴权/限流/中间件链一起牵进来，反而让"诊断面"
// 依赖"业务面"的可用性——业务卡死时恰恰是最需要 pprof 的时刻。

package obs

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/http/pprof"
	"strings"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"
)

// PprofConfig 按需剖析监听配置。
type PprofConfig struct {
	// Addr 监听地址，如 127.0.0.1:6060。空 = 关闭。
	Addr string
	// Token 非空时要求 Authorization: Bearer <token>（常数时间比对）。
	Token string
}

// StartPprof 起独立 pprof 监听。addr 为空返回 (nil, nil)＝未启用。
// 返回的 Shutdown 用于优雅停机（未启用时为 no-op）。
func StartPprof(log logx.Logger, cfg PprofConfig) (shutdown func(context.Context) error, err error) {
	if strings.TrimSpace(cfg.Addr) == "" {
		return func(context.Context) error { return nil }, nil
	}

	mux := http.NewServeMux()
	// 只注册 pprof 需要的路径，不挂 DefaultServeMux（避免别的包偷偷挂进来）。
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	mux.Handle("/debug/pprof/allocs", pprof.Handler("allocs"))
	mux.Handle("/debug/pprof/block", pprof.Handler("block"))
	mux.Handle("/debug/pprof/goroutine", pprof.Handler("goroutine"))
	mux.Handle("/debug/pprof/heap", pprof.Handler("heap"))
	mux.Handle("/debug/pprof/mutex", pprof.Handler("mutex"))
	mux.Handle("/debug/pprof/threadcreate", pprof.Handler("threadcreate"))

	var handler http.Handler = mux
	if cfg.Token != "" {
		tok := cfg.Token
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(tok)) != 1 {
				w.Header().Set("WWW-Authenticate", "Bearer")
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			mux.ServeHTTP(w, r)
		})
	}

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	// 服务面裸 goroutine 已全部收编 async.GoSafe（架构门禁 argus-no-bare-goroutine）。
	async.GoSafeLabeled("argus.obs.pprof", func() {
		if log == nil {
			// nil logger 会让 log.Info 在 GoSafe 里被恢复吞掉、监听静默不启——
			// 那是「以为开了 pprof 其实没开」的排障陷阱。要么有日志要么明确跳过。
			return
		}
		log.Info("argus.pprof.listening", "addr", cfg.Addr, "auth", cfg.Token != "")
		if lerr := srv.ListenAndServe(); lerr != nil && !errors.Is(lerr, http.ErrServerClosed) {
			if log != nil {
				log.Error("argus.pprof.serve_failed", "addr", cfg.Addr, "error", lerr.Error())
			}
		}
	})
	return srv.Shutdown, nil
}
