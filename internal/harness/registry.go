package harness

import (
	"slices"
	"strings"
	"sync"

	"github.com/oekit/pkg/errors"
)

// Registry 已装配 Harness 的名字索引（B2）。名字由装配方给（与 plugins.yaml
// 的插件名对齐），重复注册同一名字显式拒绝——静默覆盖会让 B3 的
// review_harness 选择指向非预期执行体。
type Registry struct {
	mu    sync.RWMutex
	items map[string]Harness
}

// NewRegistry 创建空登记簿。
func NewRegistry() *Registry {
	return &Registry{items: make(map[string]Harness)}
}

// Register 登记一个 Harness。
func (r *Registry) Register(name string, h Harness) error {
	if r == nil {
		return errors.New("harness: 登记簿为 nil")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("harness: 登记名不能为空")
	}
	if h == nil {
		return errors.New("harness: 登记的 Harness 为 nil")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.items == nil {
		r.items = make(map[string]Harness)
	}
	if _, dup := r.items[name]; dup {
		return errors.Wrapf(ErrDuplicate, "harness: %q 已登记", name)
	}
	r.items[name] = h
	return nil
}

// Get 按名字取 Harness。
func (r *Registry) Get(name string) (Harness, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.items[strings.TrimSpace(name)]
	return h, ok
}

// Names 返回已登记名字（字典序；新切片，调用方可安全修改）。
func (r *Registry) Names() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.items))
	for name := range r.items {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}
