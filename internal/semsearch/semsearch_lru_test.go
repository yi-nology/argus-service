package semsearch

import "testing"

func TestManagerLRUEvictionAndExplicitEvict(t *testing.T) {
	m := NewManager(nil, WithMaxIndexes(2))
	a := m.indexFor("/tmp/a")
	b := m.indexFor("/tmp/b")
	if m.indexFor("/tmp/a") != a {
		t.Fatal("命中缓存应复用同一 Index 实例")
	}
	// 访问 a 后插入 c，应淘汰最久未使用的 b。
	_ = m.indexFor("/tmp/c")
	if got := m.indexFor("/tmp/b"); got == b {
		t.Fatal("超出容量后最久未使用的目录索引应被 LRU 淘汰")
	}
	m.Evict("/tmp/a")
	m.mu.Lock()
	_, exists := m.idx["/tmp/a"]
	m.mu.Unlock()
	if exists {
		t.Fatal("Evict 后目录应被移除")
	}
}
