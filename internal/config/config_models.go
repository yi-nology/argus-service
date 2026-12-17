// config_models.go —— 命名模型档案（多模型配置）与引用解析。
//
// ARGUS_MODEL_PROFILES 支持两种写法：
//   - 内联 JSON：{"fast":{"model":"qwen-flash"},"strong":{"model":"qwen3.8-flash-2","context_tokens":131072}}
//   - JSON 文件路径（以 / 或相对路径给出，非 "{" 开头）
//
// 档案字段空项继承全局 LLMConfig（OPENAI_*）；model 可留空表示沿用全局模型名，
// 只覆盖 endpoint/key/窗口/超时。消费侧统一走 ResolveModelRef：
//   - 引用命中档案名 → 使用档案字段（空项继承全局）；
//   - 未命中 → 视为字面模型名（继承全局 BaseURL/APIKey，兼容历史 ARGUS_MODEL_*）。
package config

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"time"
)

// ModelProfile 命名模型档案（结构即差量：空字段继承全局 LLMConfig）。
type ModelProfile struct {
	Model         string `json:"model,omitempty" yaml:"model,omitempty"`
	BaseURL       string `json:"base_url,omitempty" yaml:"base_url,omitempty"`
	APIKey        string `json:"api_key,omitempty" yaml:"api_key,omitempty"`
	ContextTokens int    `json:"context_tokens,omitempty" yaml:"context_tokens,omitempty"`
	// MaxTokens 单次输出上限（0 = 继承全局；负值 = 不下发 max_tokens，兼容推理模型）。
	MaxTokens int `json:"max_tokens,omitempty" yaml:"max_tokens,omitempty"`
	// Timeout Go duration 字符串（如 "180s"）；空 = 继承全局 OPENAI_TIMEOUT。
	Timeout string `json:"timeout,omitempty" yaml:"timeout,omitempty"`
	// Protocol CLI 子进程协议（可选，目前 OCR 使用；空 = openai）。
	Protocol string `json:"protocol,omitempty" yaml:"protocol,omitempty"`
}

// TimeoutDuration 解析档案 timeout；空/非法返回 0（非法值已在装载期告警剔除）。
func (p ModelProfile) TimeoutDuration() time.Duration {
	if strings.TrimSpace(p.Timeout) == "" {
		return 0
	}
	d, err := time.ParseDuration(strings.TrimSpace(p.Timeout))
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

// ResolvedModel 一次引用解析后的生效模型参数（全局继承 + 档案覆盖 + 显式窗口覆盖）。
type ResolvedModel struct {
	Ref           string
	Profile       string // 命中档案名；空 = 字面模型名或全局默认
	Model         string
	BaseURL       string
	APIKey        string
	ContextTokens int
	MaxTokens     int
	Timeout       time.Duration
	Protocol      string
}

// NormalizeModelProfileName 校验档案名（非空、无空白/控制字符——档案名会进日志与插件声明）。
func NormalizeModelProfileName(id string) string {
	if id == "" {
		return ""
	}
	for _, r := range id {
		switch {
		case r <= 0x20 || r == 0x7f:
			return ""
		}
	}
	return id
}

// LoadModelProfiles 装载 ARGUS_MODEL_PROFILES（内联 JSON 或文件路径）。
// 配置错误留痕并回落空表（增强面配置，不拖垮启动）；返回值仅含合法条目。
// 注意：告警不打印原始 JSON（其中可能含 api_key）。
func LoadModelProfiles(spec string) map[string]ModelProfile {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil
	}
	source := spec
	var raw []byte
	if strings.HasPrefix(spec, "{") {
		source = "<inline-json>"
		raw = []byte(spec)
	} else {
		b, err := os.ReadFile(spec)
		if err != nil {
			warnBadEnv("ARGUS_MODEL_PROFILES", spec, "profile 文件不可读，按未配置模型档案继续")
			return nil
		}
		raw = b
	}

	var parsed map[string]ModelProfile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&parsed); err != nil {
		warnBadEnv("ARGUS_MODEL_PROFILES", source, "模型档案非法 JSON: "+err.Error())
		return nil
	}
	cleaned := make(map[string]ModelProfile, len(parsed))
	for name, p := range parsed {
		key := NormalizeModelProfileName(strings.TrimSpace(name))
		if key == "" {
			warnBadEnv("ARGUS_MODEL_PROFILES", "<invalid-name>", "模型档案名非法（空/含空白），条目忽略")
			continue
		}
		p.Model = strings.TrimSpace(p.Model)
		p.BaseURL = strings.TrimSpace(p.BaseURL)
		p.APIKey = strings.TrimSpace(p.APIKey)
		p.Protocol = strings.TrimSpace(p.Protocol)
		if strings.TrimSpace(p.Timeout) != "" {
			d, err := time.ParseDuration(strings.TrimSpace(p.Timeout))
			if err != nil || d <= 0 {
				warnBadEnv("ARGUS_MODEL_PROFILES", key, "timeout 非法（须为正 Go duration，如 180s），条目忽略")
				continue
			}
			p.Timeout = strings.TrimSpace(p.Timeout)
		}
		if p.ContextTokens < 0 {
			p.ContextTokens = 0
		}
		cleaned[key] = p
	}
	if len(cleaned) == 0 {
		return nil
	}
	return cleaned
}

// ResolveModelRef 解析模型引用（档案名或字面模型名）+ 可选显式窗口覆盖。
// contextTokens > 0 时优先于档案/全局窗口（对应当前 ARGUS_MODEL_*_CONTEXT_TOKENS 语义）。
// 以包级函数而非 Config 方法提供：避免 Config 方法数触及架构阈值（<=25）。
func ResolveModelRef(c *Config, ref string, contextTokens int) ResolvedModel {
	ref = strings.TrimSpace(ref)
	r := ResolvedModel{Ref: ref, Protocol: "openai"}
	if c == nil {
		return r
	}
	r.Model = c.LLM.Model
	r.BaseURL = c.LLM.BaseURL
	r.APIKey = c.LLM.APIKey
	r.ContextTokens = c.LLM.ContextToken
	r.MaxTokens = c.LLM.MaxTokens
	r.Timeout = c.LLM.Timeout
	if ref != "" {
		if p, ok := c.ModelProfiles[ref]; ok {
			r.Profile = ref
			if p.Model != "" {
				r.Model = p.Model
			}
			if p.BaseURL != "" {
				r.BaseURL = p.BaseURL
			}
			if p.APIKey != "" {
				r.APIKey = p.APIKey
			}
			if p.ContextTokens > 0 {
				r.ContextTokens = p.ContextTokens
			}
			if p.MaxTokens != 0 {
				r.MaxTokens = p.MaxTokens
			}
			if d := p.TimeoutDuration(); d > 0 {
				r.Timeout = d
			}
			if p.Protocol != "" {
				r.Protocol = p.Protocol
			}
		} else {
			r.Model = ref
		}
	}
	if contextTokens > 0 {
		r.ContextTokens = contextTokens
	}
	return r
}

// ResolvedMaxTokensParam 请求参数用 max_tokens：档案显式值优先（含负值透传），
// 否则回退全局 MaxTokensParam。
func ResolvedMaxTokensParam(c *Config, r ResolvedModel) int {
	if r.MaxTokens != 0 {
		return r.MaxTokens
	}
	if c == nil {
		return 0
	}
	return c.MaxTokensParam()
}

// ResolvedMaxOutputTokens 正向输出上限（Client/Provider 窗口派生用）：档案正值优先，
// 否则回退全局 MaxTokensResolved（负值透传不适用于窗口派生）。
func ResolvedMaxOutputTokens(c *Config, r ResolvedModel) int {
	if r.MaxTokens > 0 {
		return r.MaxTokens
	}
	if c == nil {
		return 0
	}
	return c.MaxTokensResolved()
}
