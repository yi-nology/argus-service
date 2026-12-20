// Package archifyclient 封装独立 argus-archify 无状态渲染容器的 HTTP 客户端与内容寻址缓存（#230 / #226）。
// 纪律：未配置 ARGUS_ARCHIFY_URL 时 Enabled()=false；远端超时/不可达时返回 error 由调用方
// fail-open 降级为静态列表页，不阻断审查与查询主链路。
package archifyclient

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// Archify 渲染（自动布局/走线/artifact checks）在聚合后仍需 ~10-20s，15s
	// 旧默认会把正常渲染误判超时；60s 与容器 EXEC_TIMEOUT_MS 对齐。
	defaultTimeout       = 60 * time.Second
	maxCacheItems        = 128
	maxCacheBytes        = 32 << 20 // 32 MiB 上限，防大 HTML 撑爆内存
	maxRenderBytes       = 12 << 20 // 单次渲染响应上限，超限报错而非静默截断缓存坏 HTML
	maxErrorSnippetBytes = 512
)

// Client argus-archify HTTP 客户端（含进程内 SHA-256 LRU 缓存）。
type Client struct {
	baseURL string
	hc      *http.Client

	mu       sync.Mutex
	lru      *list.List
	cache    map[string]*list.Element
	curBytes int
}

type cacheEntry struct {
	key   string
	value string
	bytes int
}

// New 构造客户端；baseURL 为空时返回 nil（调用方零开销判空或 Enabled）。
func New(baseURL string, timeout time.Duration) *Client {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return nil
	}
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	return &Client{
		baseURL: baseURL,
		hc:      &http.Client{Timeout: timeout},
		lru:     list.New(),
		cache:   map[string]*list.Element{},
	}
}

// Enabled 判断客户端是否配置了远端服务地址。
func (c *Client) Enabled() bool {
	return c != nil && c.baseURL != ""
}

// RenderRequest POST /v1/render 请求契约。
type RenderRequest struct {
	Type    string          `json:"type"`              // architecture|workflow|waterfall|sequence|dataflow|lifecycle|erd|class|tree|timeline
	IR      json.RawMessage `json:"ir"`                // 合法 Archify JSON IR 对象
	Quality string          `json:"quality,omitempty"` // showcase|standard（默认 showcase）
	Locale  string          `json:"locale,omitempty"`  // zh-CN|en
}

// CompareRequest POST /v1/compare 请求契约（Architecture Delta）。
type CompareRequest struct {
	BaseIR json.RawMessage `json:"base_ir"`
	HeadIR json.RawMessage `json:"head_ir"`
	Locale string          `json:"locale,omitempty"`
}

// Healthz 检查远端容器存活。
func (c *Client) Healthz(ctx context.Context) error {
	if !c.Enabled() {
		return errors.New("archifyclient: disabled")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("archifyclient: healthz status %d", resp.StatusCode)
	}
	return nil
}

// Render 将合法 Archify IR 渲染为自包含交互 HTML（按请求体 SHA-256 缓存）。
func (c *Client) Render(ctx context.Context, r RenderRequest) (string, error) {
	if !c.Enabled() {
		return "", errors.New("archifyclient: disabled")
	}
	if r.Quality == "" {
		r.Quality = "showcase"
	}
	body, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	return c.postHTMLCached(ctx, "/v1/render", body)
}

// Compare 对比两版 Architecture IR 产出 Architecture Delta 交互 HTML。
func (c *Client) Compare(ctx context.Context, r CompareRequest) (string, error) {
	if !c.Enabled() {
		return "", errors.New("archifyclient: disabled")
	}
	body, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	return c.postHTMLCached(ctx, "/v1/compare", body)
}

func (c *Client) postHTMLCached(ctx context.Context, path string, body []byte) (string, error) {
	sum := sha256.Sum256(body)
	cacheKey := path + ":" + hex.EncodeToString(sum[:])
	if cached, ok := c.get(cacheKey); ok {
		return cached, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("archifyclient: post %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.ContentLength > maxRenderBytes {
		return "", fmt.Errorf("archifyclient: %s content length %d exceeds %d bytes", path, resp.ContentLength, maxRenderBytes)
	}
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorSnippetBytes))
		return "", fmt.Errorf("archifyclient: %s status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxRenderBytes+1))
	if err != nil {
		return "", fmt.Errorf("archifyclient: read %s: %w", path, err)
	}
	if len(respBody) > maxRenderBytes {
		return "", fmt.Errorf("archifyclient: %s body exceeds %d bytes", path, maxRenderBytes)
	}
	htmlStr := string(respBody)
	if htmlStr == "" {
		return "", fmt.Errorf("archifyclient: %s returned empty body", path)
	}
	c.put(cacheKey, htmlStr)
	return htmlStr, nil
}

func (c *Client) get(key string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.cache[key]; ok {
		c.lru.MoveToFront(el)
		return el.Value.(*cacheEntry).value, true
	}
	return "", false
}

func (c *Client) put(key, val string) {
	sz := len(val)
	if sz > maxCacheBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.cache[key]; ok {
		ent := el.Value.(*cacheEntry)
		c.curBytes += sz - ent.bytes
		ent.value = val
		ent.bytes = sz
		c.lru.MoveToFront(el)
	} else {
		el := c.lru.PushFront(&cacheEntry{key: key, value: val, bytes: sz})
		c.cache[key] = el
		c.curBytes += sz
	}
	for c.lru.Len() > maxCacheItems || c.curBytes > maxCacheBytes {
		back := c.lru.Back()
		if back == nil {
			break
		}
		ent := back.Value.(*cacheEntry)
		delete(c.cache, ent.key)
		c.curBytes -= ent.bytes
		c.lru.Remove(back)
	}
}
