// runner_workcopy_gate.go —— 单任务级工作副本克隆失败短路门。
// 此前 OCR/SAST/CodeGraph/ImpactView/CodeSearch 5 处注入点各自独立尝试 git clone，
// 凭证或网络失效时重复退避 5 遍且全部静默吞错。挂入任务 ctx 后首次失败即短路，
// 并在报告 assembleReport 时向 rep.Degraded 明确告知研发。
package runner

import (
	"context"
	"errors"
	"sync"

	"github.com/oagentkit/guardx/logredact"
	"github.com/oekit/pkg/ctxscope"
)

var workcopyGateKey = ctxscope.NewKey[*workcopyGate]("argus/runner.workcopy_gate")

type workcopyGate struct {
	mu     sync.Mutex
	failed bool
	reason string
}

func withWorkcopyGate(ctx context.Context) context.Context {
	return ctxscope.With(ctx, workcopyGateKey, &workcopyGate{})
}

func workcopyGateFrom(ctx context.Context) *workcopyGate {
	if ctx == nil {
		return nil
	}
	g, _ := ctxscope.From(ctx, workcopyGateKey)
	return g
}

func (g *workcopyGate) shortCircuit() (error, bool) {
	if g == nil {
		return nil, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.failed {
		return nil, false
	}
	return errors.New("workcopy previously failed: " + g.reason), true
}

func (g *workcopyGate) markFailed(err error) {
	if g == nil || err == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.failed {
		g.failed = true
		g.reason = logredact.Redact(err.Error())
	}
}

func workcopyFailureReason(ctx context.Context) (string, bool) {
	g := workcopyGateFrom(ctx)
	if g == nil {
		return "", false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.reason, g.failed
}
