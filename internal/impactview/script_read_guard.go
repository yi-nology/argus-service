// script_read_guard.go —— 工作副本侧脚本有界读取守卫（#361）：函数级 diff 的
// 工作副本读取与 #333 词法扫描共用同一口径，先判常规文件（不跟随符号链接），
// 再按大小上限有界读入。回归用例见 funcdiff_script_guard_test.go。

package impactview

import (
	"os"
	"path/filepath"
)

// readDiskScript 工作副本侧脚本有界读取（#361）：先 Lstat 判常规文件（符号链接
// / 设备等非常规文件一律不读，不跟随 symlink 读仓外宿主文件），再走
// readScriptFile 的常规文件/大小上限判定与 LimitReader 兜底。
func readDiskScript(dir, rel string) ([]byte, bool) {
	path := filepath.Join(dir, relJoin(rel))
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxScriptReadBytes {
		return nil, false
	}
	return readScriptFile(path)
}

// diskScriptUnreadableNote 工作副本侧文件存在但被读取守卫拒绝（符号链接/设备
// 等非常规文件、或超过读取上限）时给出降级注记；文件确实不存在（删除口径）
// 返回空串，不额外落 note。
func diskScriptUnreadableNote(dir, rel string) string {
	info, err := os.Lstat(filepath.Join(dir, relJoin(rel)))
	if err != nil {
		return ""
	}
	if info.Mode().IsRegular() && info.Size() <= maxScriptReadBytes {
		return ""
	}
	return rel + ":工作副本侧文件非常规或超过读取上限，函数级定义按取不到口径处理"
}
