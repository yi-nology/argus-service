// config_platform_access_test.go —— 平台访问器契约（v8.11.0）：
// 读写走锁 + 拷贝替换；并发读写不撕裂（race 门下跑）。
package config

import (
	"sync"
	"testing"
)

func TestPlatformAccessors(t *testing.T) {
	c := &Config{Platforms: map[string]PlatformConfig{}}

	c.SetPlatform("gitea", PlatformConfig{Token: "a", SkipTLS: true})
	pc, ok := c.Platform("gitea")
	if !ok || pc.Token != "a" || !c.PlatformSkipTLS("gitea") {
		t.Fatalf("set/get: %+v ok=%v", pc, ok)
	}

	c.SetPlatform("gitlab", PlatformConfig{Token: "b"})
	if len(c.PlatformKeys()) != 2 || len(c.PlatformSnapshot()) != 2 {
		t.Fatal("keys/snapshot 数不对")
	}

	// 覆盖写。
	c.SetPlatform("gitea", PlatformConfig{Token: "a2"})
	if pc, _ := c.Platform("gitea"); pc.Token != "a2" {
		t.Fatal("覆盖写失败")
	}

	if !c.DeletePlatform("gitea") || c.DeletePlatform("gitea") {
		t.Fatal("delete 幂等语义错")
	}
	if _, ok := c.Platform("gitea"); ok {
		t.Fatal("删除后仍可读")
	}
}

func TestPlatformAccessorsConcurrent(t *testing.T) {
	c := &Config{Platforms: map[string]PlatformConfig{"gitea": {Token: "seed"}}}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			c.SetPlatform("p", PlatformConfig{Token: "x"})
		}(i)
		go func() {
			defer wg.Done()
			_, _ = c.Platform("gitea")
			_ = c.PlatformKeys()
			_ = c.PlatformSnapshot()
		}()
	}
	wg.Wait()
}
