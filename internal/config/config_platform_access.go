// config_platform_access.go —— 平台账户运行时读写访问器（v8.11.0）。
//
// cfg.Platforms 是启动期 env 装载的 map，直接并发读写是数据竞争；平台账户
// 管理面（/platforms CRUD）要求改账户免重启生效，因此运行时读写一律走本文件
// 的访问器（RWMutex + 拷贝替换，读者永远拿到完整旧图或新图）。env 装载期
// （config_load/validate，单线程）仍可直接写字段。
package config

import "sync"

// platformsMu 平台表运行时读写锁（键值小、写极少，拷贝替换足够）。
var platformsMu sync.RWMutex

// Platform 取单平台配置（运行时读口径）。
func (c *Config) Platform(name string) (PlatformConfig, bool) {
	platformsMu.RLock()
	defer platformsMu.RUnlock()
	pc, ok := c.Platforms[name]
	return pc, ok
}

// PlatformSkipTLS 单平台 TLS 跳过判据（读点高频小函数，免调用方取整结构）。
func (c *Config) PlatformSkipTLS(name string) bool {
	platformsMu.RLock()
	defer platformsMu.RUnlock()
	return c.Platforms[name].SkipTLS
}

// SetPlatform 写入/覆盖单平台配置（拷贝替换整表，读侧无半图态）。
func (c *Config) SetPlatform(name string, pc PlatformConfig) {
	platformsMu.Lock()
	defer platformsMu.Unlock()
	next := make(map[string]PlatformConfig, len(c.Platforms)+1)
	for k, v := range c.Platforms {
		next[k] = v
	}
	next[name] = pc
	c.Platforms = next
}

// DeletePlatform 删除单平台；返回是否确有删除（幂等）。
func (c *Config) DeletePlatform(name string) bool {
	platformsMu.Lock()
	defer platformsMu.Unlock()
	if _, ok := c.Platforms[name]; !ok {
		return false
	}
	next := make(map[string]PlatformConfig, len(c.Platforms))
	for k, v := range c.Platforms {
		if k != name {
			next[k] = v
		}
	}
	c.Platforms = next
	return true
}

// PlatformKeys 全部平台名（观测/装配面；字典序由调用方按需排序）。
func (c *Config) PlatformKeys() []string {
	platformsMu.RLock()
	defer platformsMu.RUnlock()
	out := make([]string, 0, len(c.Platforms))
	for k := range c.Platforms {
		out = append(out, k)
	}
	return out
}

// PlatformSnapshot 全表快照（range 迭代用；拷贝，调用方可自由遍历）。
func (c *Config) PlatformSnapshot() map[string]PlatformConfig {
	platformsMu.RLock()
	defer platformsMu.RUnlock()
	out := make(map[string]PlatformConfig, len(c.Platforms))
	for k, v := range c.Platforms {
		out[k] = v
	}
	return out
}
