package requirement

import (
	"errors"
	"io/fs"
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

type fakeEvidenceReader struct{ files map[string][]string }

func (f fakeEvidenceReader) ReadLines(path string) ([]string, error) {
	lines, ok := f.files[path]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return lines, nil
}
func (f fakeEvidenceReader) HeadSHA() string { return "sha" }

// TestEnforceEvidenceScopedWithReader_UnchangedFile 兼容性保持类 AC 的证据可能指向
// 未变更但真实存在的仓内文件；reader 能确认文件+行号存在时应放行，reader 失败/
// 越界/缺失仍降级（不削弱防编造防线）。
func TestEnforceEvidenceScopedWithReader_UnchangedFile(t *testing.T) {
	changed := map[string]bool{"docs/x.md": true}
	reader := fakeEvidenceReader{files: map[string][]string{
		"internal/db/contracts.go": {"package db", "", "func Contract() {}"},
	}}
	mk := func(ev string) *plugin.ComplianceReport {
		return &plugin.ComplianceReport{Checks: []plugin.ACCheck{
			{ID: "AC-1", Status: plugin.ACImplemented, Evidence: ev, Detail: "兼容性保持，本 MR 无需改动"},
		}}
	}
	rep := mk("internal/db/contracts.go:3")
	if n := EnforceEvidenceScopedWithReader(rep, changed, reader); n != 0 || rep.Checks[0].Status != plugin.ACImplemented {
		t.Fatalf("真实未变更文件证据应放行: n=%d status=%s", n, rep.Checks[0].Status)
	}
	// 无 reader 时保持旧严格语义（不在变更集内降级）。
	if n := EnforceEvidenceScoped(mk("internal/db/contracts.go:3"), changed); n != 1 {
		t.Fatalf("无 reader 仍应降级: n=%d", n)
	}
	// 文件不存在 / 行号越界仍降级。
	if rep2 := mk("internal/db/missing.go:1"); EnforceEvidenceScopedWithReader(rep2, changed, reader) != 1 {
		t.Fatal("不存在文件应降级")
	}
	if rep3 := mk("internal/db/contracts.go:99"); EnforceEvidenceScopedWithReader(rep3, changed, reader) != 1 {
		t.Fatal("行号越界应降级")
	}
	// reader 基础设施错误（非 NotExist）保守降级。
	rep4 := mk("internal/db/contracts.go:1")
	errReader := fakeEvidenceReader{files: map[string][]string{}}
	if EnforceEvidenceScopedWithReader(rep4, changed, errReader) != 1 {
		t.Fatal("文件缺失应降级")
	}
	_ = errors.Is(fs.ErrNotExist, fs.ErrNotExist)
}

// TestEnforceEvidenceScopedWithReader_RequiresExistingDetail 未变更文件证据若没有
// "无需改动/兼容性保持"等明示，即便文件存在也必须降级——防止 R3 用既有代码
// 冒领本次未提交的改动（线上 t-d84 MR 仅改配置却声称代码已改）。
func TestEnforceEvidenceScopedWithReader_RequiresExistingDetail(t *testing.T) {
	changed := map[string]bool{"deploy/k8s/prod/10-config.yaml": true}
	reader := fakeEvidenceReader{files: map[string][]string{
		"internal/db/contracts.go": {"package db", "", "func Contract() {}"},
	}}
	rep := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
		{ID: "AC-1", Status: plugin.ACImplemented, Evidence: "internal/db/contracts.go:3", Detail: "Go 侧已改为新仓库"},
	}}
	if n := EnforceEvidenceScopedWithReader(rep, changed, reader); n != 1 || rep.Checks[0].Status != plugin.ACUnverifiable {
		t.Fatalf("无既有语义说明的未变更证据应降级: n=%d status=%s", n, rep.Checks[0].Status)
	}
}
