// platform_accounts.go —— 平台账户启动期装载（v8.11.0；v9.7.0 字段级合并）：
// platform_accounts 的 canonical 行（tenant_id='default'）按字段覆盖 env 装配
// 的同名平台，随后 SDKCtx 构造即拿到合并后的凭证。运行期写入走
// service.applyPlatformRuntime（免重启）。
//
// v9.7.0 修复：历史实现整行替换 PlatformConfig，把 env 的 ConditionalRequests/
// WebhookEvents/GitHub App 三件套与留空的 BaseURL 一并清零；现走
// config.MergePlatformConfig（空串继承 env、三件套恒继承）。

package bootstrap

import (
	"context"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// LoadPlatformAccounts 把平台账户行并入 cfg.Platforms（必须在 NewSDKCtx 之前
// 调用——SDK 客户端在装配期一次性构造）。失败只告警不阻断（env 凭证仍可用）。
func LoadPlatformAccounts(store *storage.Store, cfg *config.Config, log logx.Logger) {
	if store == nil || cfg == nil {
		return
	}
	rows, err := store.ListPlatformAccounts(context.Background())
	if err != nil {
		log.Warn("argus.platforms.load_failed", "error", err.Error())
		return
	}
	for _, row := range rows {
		if row.Key == "" {
			continue
		}
		env, _ := config.EnvPlatform(cfg, row.Key)
		override := config.PlatformConfig{
			BaseURL:    row.BaseURL,
			Token:      row.Token,
			WriteToken: row.WriteToken,
			Secret:     row.Secret,
			TokenStyle: row.TokenStyle,
			SkipTLS:    row.SkipTLS,
		}
		pc := config.MergePlatformConfig(env, override, true)
		cfg.SetPlatform(row.Key, pc)
		log.Info("argus.platforms.loaded", "key", row.Key, "base_url", pc.BaseURL)
	}
}

// EnsurePlatformBaseline 首次启动幂等捕获"已装配平台"基线（v9.7.0）：
// 快照 = 当前有效装配面（env 凭证 / DB 账户 token / GitHub App）。已装配默认开、
// 之后新增平台默认关；零平台冷启动写空集同样合法。
//
// 必须在 LoadPlatformAccounts 之后、server 开始处理请求之前调用（main.runApp）。
func EnsurePlatformBaseline(store *storage.Store, cfg *config.Config, log logx.Logger) {
	if store == nil || cfg == nil {
		return
	}
	keys := make([]string, 0, len(config.SupportedPlatforms))
	for _, name := range config.SupportedPlatforms {
		if pc, ok := cfg.Platform(name); ok && (pc.Token != "" || pc.GitHubAppEnabled()) {
			keys = append(keys, name)
		}
	}
	captured, err := store.CapturePlatformBaselineIfAbsent(context.Background(), keys)
	if err != nil {
		log.Warn("argus.platforms.baseline_capture_failed", "error", err.Error())
		return
	}
	if captured {
		log.Info("argus.platforms.baseline_captured", "platforms", keys)
	}
}
