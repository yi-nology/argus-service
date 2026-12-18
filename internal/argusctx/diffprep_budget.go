// diffprep_budget.go —— diffprep 预算推导（从 diffprep.go 拆出，守 400 行文件阈值）。

package argusctx

// singleFileLimit 按总量推导单文件上限：总量/50，不低于全局下限。
func singleFileLimit(totalLimit int) int {
	if totalLimit <= 0 {
		return SingleFileMaxChars
	}
	n := totalLimit / 50
	if n < SingleFileMaxChars {
		n = SingleFileMaxChars
	}
	return n
}
