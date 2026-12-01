// Q&A 会话（v3.3 P5）：@argus 追问的多轮上下文。一个 PR 一条会话，
// 历史按轮次封顶 + 时效过期——追问超过时效视为新话题（避免跨天误连语境）。

package storage

import (
	"context"
	"time"
)

// QASession 单个 PR 的问答历史（tenant 入主键，#86：同坐标 PR 跨租户会话隔离）。
type QASession struct {
	// SessionKey 形如 "gitea:owner/repo#12"（一 PR 一会话，per-tenant）。
	SessionKey  string `gorm:"column:session_key;primaryKey;size:160"`
	TenantID    string `gorm:"column:tenant_id;size:64;not null;default:default;primaryKey"`
	HistoryJSON string `gorm:"column:history_json;type:text"` // []QATurn 序列化
	// Summary 滚动摘要（v3.12.0，G2）：verbatim 注入只保留最近 maxTurns 轮，
	// 被淘汰轮次的要点由 QA 模型增量压缩进本字段（失败则不更新——退化为纯 FIFO）。
	Summary   string    `gorm:"column:summary;type:text"`
	UpdatedAt time.Time `gorm:"column:updated_at;index"`
}

func (QASession) TableName() string { return "qa_sessions" }

// QATurn 单轮问答。
type QATurn struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
	At       string `json:"at"` // RFC3339
}

// GetQASession 读会话（不存在返回 nil, nil）。过期（超 ttl）视为无会话。
func (s *Store) GetQASession(ctx context.Context, sessionKey string, ttl time.Duration) (*QASession, error) {
	return getQASession(s, ctx, sessionKey, ttl)
}

// SaveQASession 保存会话（UPSERT）。
func (s *Store) SaveQASession(ctx context.Context, sess *QASession) error {
	return saveQASession(s, ctx, sess)
}

// SaveQASessionCas 条件保存（乐观锁，深挖修复）：check=true 时仅当库中 updated_at
// 等于 expect 才写入——Q&A 的「读历史→追加→覆盖写」在并发评论下会互相丢轮次
// （多副本的内存节流各持一份，挡不住跨副本并发）。返回 written=false = 有并发写入。
func (s *Store) SaveQASessionCas(ctx context.Context, sess *QASession, expect time.Time, check bool) (bool, error) {
	return saveQASessionCas(s, ctx, sess, expect, check)
}

// DeleteQASession 清空会话（v9.5.0 控制台「清空会话」）。
// 租户谓词由 gorm 回调自动注入（表带 tenant_id 列；与读路径同源），无软删除列=真删。
func (s *Store) DeleteQASession(ctx context.Context, sessionKey string) error {
	return deleteQASession(s, ctx, sessionKey)
}
