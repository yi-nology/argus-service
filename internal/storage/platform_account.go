// platform_account.go —— 平台账户存储（v8.11.0）：platform_accounts 表，
// git 托管平台的实例地址与凭据配置（管理面 CRUD，替代纯 env 装载的运维盲区）。
// 安全纪律：Token/WriteToken/Secret 为写入面（write-only）——任何读接口不得
// 回显明文（列表/详情只回 has_token/has_secret 布尔与掩码指纹）；日志面走
// logredact 同口径。行数=平台数（个位数），List 全量返回。

package storage

import (
	"context"
	"time"
)

// PlatformAccount 平台账户行（v9.7.0 起实例级）。
//
// 历史：v8.11.0 建表时 tenant_id 入主键（#87 纪律）；但运行时 cfg.Platforms
// 是全局单例，DB 账户按租户分区只造成跨租户串写（bootstrap 只加载 default
// 租户，运行期任何租户 admin 写入都会改全局）。v9.7.0 起平台账户定为
// **实例级**：canonical 行恒为 tenant_id='default'，历史其它租户行保留但
// 不生效（回滚安全）。存储层所有读写显式带 tenant_id='default' 谓词并
// tenant.WithoutScope，禁止再按请求租户切分。
type PlatformAccount struct {
	// TenantID 实例命名空间（恒 default；列保留以兼容历史行与回滚）。
	TenantID string `gorm:"column:tenant_id;size:64;not null;default:default;primaryKey"`
	// Key 平台键（小写，gitea/github/gitlab…或自定义实例名；requirePlatform 同词表）。
	Key  string `gorm:"column:key;size:32;primaryKey"`
	Name string `gorm:"column:name;size:128;not null"`
	Type string `gorm:"column:type;size:32;not null"` // 平台类型（SDK 派发判据）
	// BaseURL 实例地址（GitHub 公网可空；API 面与 clone 主机派生单源）。
	BaseURL string `gorm:"column:base_url;size:255"`
	// Token 访问令牌（写入面；读接口只回 has_token）。
	Token string `gorm:"column:token;size:512"`
	// WriteToken 写凭证分离（缺省回落 Token）。
	WriteToken string `gorm:"column:write_token;size:512"`
	// Secret webhook 签名密钥（写入面；读接口只回 has_secret）。
	Secret string `gorm:"column:secret;size:255"`
	// TokenStyle 认证头风格覆盖（bearer/private；空=平台默认）。
	TokenStyle string `gorm:"column:token_style;size:16"`
	// SkipTLS 跳过 TLS 校验（内网自签证书场景）。
	SkipTLS bool `gorm:"column:skip_tls;not null;default:false"`
	// IsDefault 默认平台（新建审查表单缺省；同 key 冲突时后写覆盖）。
	IsDefault bool `gorm:"column:is_default;not null;default:false"`
	// LastTestAt/LastTestResult 连接测试留痕（result=ok/err:<msg>）。
	LastTestAt     *time.Time `gorm:"column:last_test_at"`
	LastTestResult string     `gorm:"column:last_test_result;size:255"`
	// UpdatedBy 写入者 token 指纹（TokenFPFromContext，sha256 前 8 hex）。
	UpdatedBy string    `gorm:"column:updated_by;size:64"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (PlatformAccount) TableName() string { return "platform_accounts" }

// GetPlatformAccount 单账户；无行返回 (nil, nil)。
func (s *Store) GetPlatformAccount(ctx context.Context, key string) (*PlatformAccount, error) {
	return getPlatformAccount(s, ctx, key)
}

// UpsertPlatformAccount 写入（覆盖整行）；同主键行更新而非新增。
func (s *Store) UpsertPlatformAccount(ctx context.Context, row *PlatformAccount) error {
	return upsertPlatformAccount(s, ctx, row)
}

// DeletePlatformAccount 删除单账户；返回是否确有删除（幂等）。
func (s *Store) DeletePlatformAccount(ctx context.Context, key string) (bool, error) {
	return deletePlatformAccount(s, ctx, key)
}

// ListPlatformAccounts 全量账户（key 字典序，观测面确定性）。
func (s *Store) ListPlatformAccounts(ctx context.Context) ([]*PlatformAccount, error) {
	return listPlatformAccounts(s, ctx)
}

// UpdatePlatformAccountTest 连接测试结果回填（不触碰凭据面）。
func (s *Store) UpdatePlatformAccountTest(ctx context.Context, key, result string) error {
	return updatePlatformAccountTest(s, ctx, key, result)
}

// ReloadSecretBox 从环境变量重新装载凭据主密钥与历史密钥（密钥轮换与测试用）。
func (s *Store) ReloadSecretBox() { reloadSecretBox(s) }

// RotatePlatformAccountSecrets 使用当前主密钥原地重加密所有平台账户凭据。
func (s *Store) RotatePlatformAccountSecrets(ctx context.Context) (int, error) {
	return rotatePlatformAccountSecrets(s, ctx)
}
