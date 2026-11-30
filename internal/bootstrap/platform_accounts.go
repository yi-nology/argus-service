// platform_accounts.go —— 平台账户启动期装载（v8.11.0）：platform_accounts 表
// 的行覆盖 env 装配的同名平台（DB 是管理面写入的现行态），随后 SDKCtx 构造
// 即拿到合并后的凭证。运行期写入走 service.applyPlatformRuntime（免重启）。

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
		pc := config.PlatformConfig{
			BaseURL:    row.BaseURL,
			Token:      row.Token,
			WriteToken: row.WriteToken,
			Secret:     row.Secret,
			TokenStyle: row.TokenStyle,
			SkipTLS:    row.SkipTLS,
		}
		cfg.SetPlatform(row.Key, pc)
		log.Info("argus.platforms.loaded", "key", row.Key, "base_url", row.BaseURL)
	}
}
