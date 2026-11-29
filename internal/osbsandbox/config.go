// config.go —— OpenSandbox 后端的部署配置面（env 驱动，装配早期一次性写入）。
//
// 与 acpxsandbox/settings.go 同一纪律：部署级单例、解析失败**不回落缺省**——
// 错误带到装配点显式停用，不出现「配错了但照跑」。未配置端点 = 未装配，
// 一切执行路径保持原样（本地 execx / acpx 子进程）。
//
// 环境变量面：
//
//	ARGUS_OSB_ENDPOINT      lifecycle 基址（如 http://127.0.0.1:8080；空 = 未装配）
//	ARGUS_OSB_API_KEY       API key（OPEN-SANDBOX-API-KEY 头；可空 = 无鉴权部署）
//	ARGUS_OSB_ISOLATION     container | vm（缺省 container；vm = Firecracker 部署由宿主签字）
//	ARGUS_OSB_EGRESS_DENY   true ⇒ 每沙箱下发 deny-all 出站策略并读回校验
//	ARGUS_OSB_VERIFY_IMAGE  确定性验证的沙箱镜像（空 = 验证仍走本地 execx）
//	ARGUS_OSB_AGENT_IMAGE   agent 执行面的缺省沙箱镜像（空 = agent 仍走本地
//	                         acpx 子进程；镜像须含 agent CLI）
//	ARGUS_OSB_AGENT_IMAGE_MAP 按 agent 名覆盖镜像（逗号分隔 "claude=img:tag,
//	                         codex=img:tag"；键 = argv[0] 基名）
//	ARGUS_OSB_MOUNT_ALLOW   挂载白名单（逗号分隔的宿主绝对路径前缀；空 = 拒绝一切挂载）
//	ARGUS_OSB_MOUNT_WRITABLE true ⇒ 允许读写挂载（缺省只读，可写是暴露面）
//
// 挂载是**两道闸**：ARGUS_OSB_MOUNT_ALLOW 是客户端白名单（fail-closed），
// 服务端 [storage].allowed_host_paths 是第二道（真服务实测：服务端空表 = 全拒
// 而不是全放）。两道都得放行才挂得上——验证路径的 workRoot 要同时进两边。
package osbsandbox

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"

	"github.com/yi-nology/goagent-kernel/backend"
)

// Logger 本包需要的最小日志面（与 acpxsandbox.Logger 同构：不依赖完整 logx）。
type Logger interface {
	Info(msg string, keysAndValues ...any)
	Warn(msg string, keysAndValues ...any)
}

// Settings 部署配置的不可变快照。
type Settings struct {
	Endpoint    string
	APIKey      string
	Isolation   backend.Isolation
	EgressDeny  bool
	VerifyImage string
	AgentImage  string            // agent 执行面缺省沙箱镜像（空 = agent 不进沙箱）
	AgentImages map[string]string // 按 argv[0] 基名覆盖镜像
	Mounts      MountPolicy
}

type settings struct {
	cfg Settings
	err error
	log Logger
}

var current atomic.Pointer[settings]

// ConfigureFromEnv 从 ARGUS_OSB_* 装配 OpenSandbox 后端配置。
func ConfigureFromEnv(log Logger) {
	cfg := Settings{
		Endpoint:    strings.TrimSpace(os.Getenv(envEndpoint)),
		APIKey:      strings.TrimSpace(os.Getenv(envAPIKey)),
		EgressDeny:  strings.TrimSpace(os.Getenv(envEgressDeny)) == "true",
		VerifyImage: strings.TrimSpace(os.Getenv(envVerifyImage)),
		AgentImage:  strings.TrimSpace(os.Getenv(envAgentImage)),
		AgentImages: parseImageMap(os.Getenv(envAgentImageMap)),
	}
	s := &settings{cfg: cfg, log: log}
	if cfg.Endpoint == "" {
		current.Store(s) // 未装配（err=nil 且 Endpoint 空 ⇒ Current() 报未配置）
		if log != nil {
			log.Info("argus.osbsandbox.not_configured")
		}
		return
	}
	iso, err := parseIsolation(strings.TrimSpace(os.Getenv(envIsolation)))
	s.cfg.Isolation = iso // parseIsolation 对空串给缺省 container；非法值得到 err
	if err != nil {
		s.err = err
	}
	s.cfg.Mounts = MountPolicy{
		AllowedSources: splitList(os.Getenv(envMountAllow)),
		AllowWritable:  strings.TrimSpace(os.Getenv(envMountWrite)) == "true",
	}
	current.Store(s)
	if log != nil {
		if s.err != nil {
			log.Warn("argus.osbsandbox.config_invalid", "error", s.err.Error())
			return
		}
		log.Info("argus.osbsandbox.configured", "endpoint", s.cfg.Endpoint,
			"isolation", s.cfg.Isolation.String(), "egress_deny", s.cfg.EgressDeny,
			"verify_image", s.cfg.VerifyImage, "mount_allow", len(s.cfg.Mounts.AllowedSources))
	}
}

// Configure 设置全局配置（测试入口与 ConfigureFromEnv 共用同一条解析线）。
func Configure(cfg Settings, log Logger) {
	s := &settings{cfg: cfg, log: log}
	if cfg.Endpoint == "" {
		s.err = fmt.Errorf("osbsandbox: 未配置端点")
	}
	if cfg.Isolation != backend.IsolationContainer && cfg.Isolation != backend.IsolationVM {
		s.err = fmt.Errorf("osbsandbox: 隔离声明 %d 不可兑现（只接受 container/vm）", uint8(cfg.Isolation))
	}
	current.Store(s)
}

// Current 取当前配置：第二返回值 false = 未装配或配置非法（调用方走原路径）。
func Current() (Settings, bool) {
	s := current.Load()
	if s == nil || s.err != nil || s.cfg.Endpoint == "" {
		return Settings{}, false
	}
	return s.cfg, true
}

// NewBackend 按配置构造后端（调用方自己决定登记进哪个 backend.Registry）。
func (c Settings) NewBackend() *OpenSandbox {
	opts := []OpenSandboxOption{
		WithOpenSandboxEndpoint(c.Endpoint),
		WithOpenSandboxAPIKey(c.APIKey),
		WithOpenSandboxIsolation(c.Isolation),
		WithOpenSandboxMountPolicy(c.Mounts),
	}
	if c.EgressDeny {
		opts = append(opts, WithOpenSandboxEgressDeny(true))
	}
	return NewOpenSandbox(opts...)
}

func parseIsolation(s string) (backend.Isolation, error) {
	switch s {
	case "", "container":
		return backend.IsolationContainer, nil
	case "vm":
		return backend.IsolationVM, nil
	default:
		return backend.IsolationNone, fmt.Errorf("osbsandbox: 隔离档位 %q 不在词表（container|vm）", s)
	}
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseImageMap 解析 "name=img,name2=img2" 形态的镜像覆盖表（空段跳过）。
func parseImageMap(s string) map[string]string {
	var out map[string]string
	for _, kv := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(kv), "=")
		if !ok || k == "" || v == "" {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[k] = v
	}
	return out
}

const (
	envEndpoint      = "ARGUS_OSB_ENDPOINT"
	envAPIKey        = "ARGUS_OSB_API_KEY"
	envIsolation     = "ARGUS_OSB_ISOLATION"
	envEgressDeny    = "ARGUS_OSB_EGRESS_DENY"
	envVerifyImage   = "ARGUS_OSB_VERIFY_IMAGE"
	envAgentImage    = "ARGUS_OSB_AGENT_IMAGE"
	envAgentImageMap = "ARGUS_OSB_AGENT_IMAGE_MAP"
	envMountAllow    = "ARGUS_OSB_MOUNT_ALLOW"
	envMountWrite    = "ARGUS_OSB_MOUNT_WRITABLE"
)
