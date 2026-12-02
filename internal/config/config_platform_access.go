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

// snapshotEnvPlatforms 固化 env 装配快照（Load 末尾单线程调用；之后只读）。
func snapshotEnvPlatforms(c *Config) {
	env := make(map[string]PlatformConfig, len(c.Platforms))
	for k, v := range c.Platforms {
		env[k] = v
	}
	c.platformEnv = env
}

// EnvPlatform 启动期 env 装配值（覆盖继承基线与删除回退面；不可变）。
func EnvPlatform(c *Config, name string) (PlatformConfig, bool) {
	pc, ok := c.platformEnv[name]
	return pc, ok
}

// MergePlatformConfig 平台账户覆盖 → 有效配置（v9.7.0 字段级继承）。
//
// 规则（与 docs/design/platform-accounts-multitenant-design.md §3 对齐）：
//   - 字符串字段（BaseURL/Token/WriteToken/Secret/TokenStyle）非空才覆盖；
//     空 = 继承 env——修「整行替换把 env URL/凭据丢掉」。
//   - SkipTLS 由调用方显式表态（账户行存在即用账户值；新建 UI 预填 env 有效值）。
//   - ConditionalRequests/WebhookEvents/GitHubApp 三件套恒继承 env——平台账户
//     页不表达这些字段，覆盖不得把它们清零。
func MergePlatformConfig(base, override PlatformConfig, overrideSkipTLS bool) PlatformConfig {
	merged := base
	if override.BaseURL != "" {
		merged.BaseURL = override.BaseURL
	}
	if override.Token != "" {
		merged.Token = override.Token
	}
	if override.WriteToken != "" {
		merged.WriteToken = override.WriteToken
	}
	if override.Secret != "" {
		merged.Secret = override.Secret
	}
	if override.TokenStyle != "" {
		merged.TokenStyle = override.TokenStyle
	}
	if overrideSkipTLS {
		merged.SkipTLS = override.SkipTLS
	}
	return merged
}

// RestoreEnvPlatform 删除账户覆盖后的回退：env 有配置则恢复，否则摘除。
// 返回恢复后的配置与是否存在（false = 调用方需确保平台已摘除）。
func RestoreEnvPlatform(c *Config, name string) (PlatformConfig, bool) {
	if pc, ok := EnvPlatform(c, name); ok {
		c.SetPlatform(name, pc)
		return pc, true
	}
	c.DeletePlatform(name)
	return PlatformConfig{}, false
}
