// compat_env.go —— 兼容套件的环境读取缝（测试专用，便于 grep）。
package adaptercompat

import "os"

func testEnv(key string) string { return os.Getenv(key) }
