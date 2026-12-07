// obs_evidence.go —— 证据等级分布指标（V12 质量治理，从 obs.go 拆出过 400 行阈值）：
// argus_findings_evidence_total{level,status,tenant}。
package obs

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/yi-nology/argus/internal/plugin"
)

var findingsEvidence = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "argus_findings_evidence_total", Help: "证据等级分布（E0-E3）",
}, []string{"level", "status", "tenant"})

// registerFindingsEvidence 挂接 plugin 证据等级钩子（Init 调用）。
func registerFindingsEvidence() {
	plugin.HookFindingsEvidence = func(tenant, level, status string, n int) {
		findingsEvidence.WithLabelValues(level, status, tenant).Add(float64(n))
	}
}
