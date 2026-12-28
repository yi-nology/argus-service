// shell_bypass_test.go —— shell -c 选项后置与反斜杠转义命令名绕过回归（#317/#318）。

package execpolicy_test

import (
	"errors"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/execpolicy"
)

// TestCheckArgvShellOptionAfterC `-c` 后仍可出现 shell 选项（-x/--/-o pipefail），
// 真正的命令串是选项结束后的首个操作数（#317）：不得把 -x/-- 当脚本放行。
func TestCheckArgvShellOptionAfterC(t *testing.T) {
	resetMode(t)
	execpolicy.Configure(execpolicy.ModeEnforce, logx.Nop())

	denied := [][]string{
		{"sh", "-c", "-x", "rm -rf /"},
		{"bash", "-c", "-x", "rm -rf /"},
		{"sh", "-c", "--", "rm -rf /"},
		{"sh", "-c", "-e", "-u", "rm -rf /"},
		{"bash", "-c", "-o", "pipefail", "rm -rf /"},
		{"bash", "-c", "-O", "extglob", "rm -rf /"},
		{"sh", "-c", "-o"},
	}
	for _, argv := range denied {
		if err := execpolicy.CheckArgv(argv); !errors.Is(err, execpolicy.ErrDenied) {
			t.Errorf("CheckArgv(%q) = %v，期望拒绝", argv, err)
		}
	}

	allowed := [][]string{
		{"sh", "-c", "-x", "git status"},
		{"sh", "-c", "--", "git status"},
		{"bash", "-eo", "pipefail", "-c", "git status"},
	}
	for _, argv := range allowed {
		if err := execpolicy.CheckArgv(argv); err != nil {
			t.Errorf("CheckArgv(%q) = %v，期望放行", argv, err)
		}
	}
}

// TestCheckArgvShellEscapedCommandName `-c` 脚本内反斜杠转义命令名（r\m / ch\mod）
// 在真实 shell 中等价于 rm/chmod（#318）：basename 判据与 cmdpolicy 前缀判据
// 都必须先按 shell 语义反转义。
func TestCheckArgvShellEscapedCommandName(t *testing.T) {
	resetMode(t)
	execpolicy.Configure(execpolicy.ModeEnforce, logx.Nop())

	denied := [][]string{
		{"sh", "-c", "r\\m -rf /"},
		{"sh", "-c", "ch\\mod 777 /"},
		{"sh", "-c", "/bin/r\\m -rf /"},
		{"sh", "-c", "ch\\own root x"},
		{"bash", "-c", "\\rm -rf /"},
		{"bash", "-lc", "r\\m -rf /"},
		// #360：引号混合转义命令名（SglQuoted/DblQuoted + Lit 多 part）——
		// 真实 shell 展开后即 rm/chmod；内层取不到单字面量时曾整条跳过。
		{"sh", "-c", "'r'\\m -rf /"},
		{"sh", "-c", "\"r\"\\m -rf /"},
		{"sh", "-c", "'ch'\\mod 777 /"},
		{"sh", "-c", "\"c\"h\\mod 777 /"},
		{"sh", "-c", "\"r\"m -rf /"},
		{"sh", "-c", "'r'm -rf /"},
	}
	for _, argv := range denied {
		if err := execpolicy.CheckArgv(argv); !errors.Is(err, execpolicy.ErrDenied) {
			t.Errorf("CheckArgv(%q) = %v，期望拒绝", argv, err)
		}
	}

	// 转义只出现在参数里不是命令名：不误伤。单引号内的反斜杠是字面量
	// （'r\m' 展开后命令名是 r\m 而非 rm），不得二次反转义成误拒。
	allowed := [][]string{
		{"sh", "-c", "echo hello\\ world"},
		{"sh", "-c", "printf %s hi"},
		{"sh", "-c", "'r\\m' -rf /"},
	}
	for _, argv := range allowed {
		if err := execpolicy.CheckArgv(argv); err != nil {
			t.Errorf("CheckArgv(%q) = %v，期望放行", argv, err)
		}
	}
}
