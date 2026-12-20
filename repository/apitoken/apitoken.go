// Package apitoken 是 API Token 的数据访问（GORM）。仓储只提供带属主条件
// 的方法，不提供按主键直取的通用方法（ADR-0006）；接口定义在使用它的
// services/token 包里。唯一的例外是按 public_id 定位：它是全局唯一的
// 业务键，hook 鉴权先按它定位记录，再校验散列与属主状态。
package apitoken

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// Store 是 API Token 的仓储实现。db 是默认连接；事务经由 context 传播
// （pkg/dbtx），本包不自己开启事务。
type Store struct {
	db *gorm.DB
}

// NewStore 返回仓储实现。db 由装配层传入。
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

// CreateAPIToken 插入一条 Token。public_id 的唯一性由数据库约束保证，
// 重复创建返回 gorm.ErrDuplicatedKey 的包装错误。
func (s *Store) CreateAPIToken(ctx context.Context, tok *model.APIToken) error {
	if err := dbtx.From(ctx, s.db).Create(tok).Error; err != nil {
		return fmt.Errorf("failed to create api token: %w", err)
	}
	return nil
}

// GetAPITokenByID 取属主下的一条 Token；不存在或不属于该用户都返回
// model.ErrNotFound（不泄露资源是否存在，ADR-0006）。
func (s *Store) GetAPITokenByID(ctx context.Context, userID, tokenID string) (*model.APIToken, error) {
	var tok model.APIToken
	err := dbtx.From(ctx, s.db).
		Where("id = ? AND user_id = ?", tokenID, userID).
		First(&tok).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("API Token %s 不存在: %w", tokenID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get api token by id: %w", err)
	}
	return &tok, nil
}

// PublicIDOf 取属主一条 Token 行的 public_id（票 68：详情 conversation 块的
// agent_id 由网页行的接入码反查）。不存在或不属于该用户返回 model.ErrNotFound。
func (s *Store) PublicIDOf(ctx context.Context, userID, tokenID string) (string, error) {
	var publicID string
	err := dbtx.From(ctx, s.db).Model(&model.APIToken{}).
		Select("public_id").
		Where("user_id = ? AND id = ?", userID, tokenID).
		Scan(&publicID).Error
	if err != nil {
		return "", fmt.Errorf("failed to get api token public id: %w", err)
	}
	if publicID == "" {
		return "", fmt.Errorf("API Token %s 不存在: %w", tokenID, model.ErrNotFound)
	}
	return publicID, nil
}

// GetAPITokenByPublicID 按唯一业务键 public_id 定位 Token（hook 鉴权入口，
// 与 login_sessions 的 refresh_hash 同一先例）。查不到返回 model.ErrNotFound。
func (s *Store) GetAPITokenByPublicID(ctx context.Context, publicID string) (*model.APIToken, error) {
	var tok model.APIToken
	err := dbtx.From(ctx, s.db).Where("public_id = ?", publicID).First(&tok).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("API Token public_id %s 不存在: %w", publicID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get api token by public id: %w", err)
	}
	return &tok, nil
}

// ListAPITokensByUser 列出属主的全部 Token，新的在前。
// 已吊销的也在列表里（带 revoked_at，api.md 第 6 节的列表含它）。
func (s *Store) ListAPITokensByUser(ctx context.Context, userID string) ([]model.APIToken, error) {
	var toks []model.APIToken
	err := dbtx.From(ctx, s.db).
		Where("user_id = ?", userID).
		Order("created_at DESC, id DESC").
		Find(&toks).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list api tokens: %w", err)
	}
	return toks, nil
}

// CountValidAPITokensByUser 统计属主在 at 时刻仍有效的 Token 数：
// 未吊销且未过期。“每个用户最多 20 个有效 Token”的计数口径。
func (s *Store) CountValidAPITokensByUser(ctx context.Context, userID string, at time.Time) (int64, error) {
	var count int64
	if err := dbtx.From(ctx, s.db).Model(&model.APIToken{}).
		Where("user_id = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)", userID, at).
		Count(&count).Error; err != nil {
		return 0, fmt.Errorf("failed to count valid api tokens: %w", err)
	}
	return count, nil
}

// GetAgentTokenByPublicID 取属主一条有效的 purpose=agent Token（票 05b）：
// public_id 是代理面板的 agent_id（与 auth_ok 一致）。不存在、不属于该
// 属主、用途不是 agent、已吊销或已过期都返回 model.ErrNotFound——远程入口
// 按 404 隐藏资源存在性（ADR-0006）。
func (s *Store) GetAgentTokenByPublicID(ctx context.Context, userID, publicID string, at time.Time) (*model.APIToken, error) {
	var tok model.APIToken
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND public_id = ? AND purpose = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)",
			userID, publicID, model.APITokenPurposeAgent, at).
		First(&tok).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("agent token %s 不存在: %w", publicID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get agent token by public id: %w", err)
	}
	return &tok, nil
}

// ListValidAgentTokensByUser 列出属主在 at 时刻有效的 purpose=agent Token
// （票 05b 代理面板的数据源）：已吊销/已过期的不返回（面板只展示可用的
// 代理接入）。新建的在前，与 Token 列表同一排序。
func (s *Store) ListValidAgentTokensByUser(ctx context.Context, userID string, at time.Time) ([]model.APIToken, error) {
	var toks []model.APIToken
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND purpose = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)",
			userID, model.APITokenPurposeAgent, at).
		Order("created_at DESC, id DESC").
		Find(&toks).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list valid agent tokens: %w", err)
	}
	return toks, nil
}

// UpdateAPITokenPolicy 更新属主一条 Token 的值守策略，返回更新后的完整行。
// 只动属主的记录；行不存在或不属于该用户时返回 model.ErrNotFound。
// 字段按 patch 的非 nil 项落库，event_policy 由调用方编码成 JSON 文本。
func (s *Store) UpdateAPITokenPolicy(ctx context.Context, userID, tokenID string, patch model.APITokenPolicyPatch) (*model.APIToken, error) {
	fields := map[string]any{}
	if patch.WatchMode != nil {
		fields["watch_mode"] = *patch.WatchMode
	}
	if patch.EventPolicy != nil {
		fields["event_policy"] = *patch.EventPolicy
	}
	if patch.StopHoldSeconds != nil {
		fields["stop_hold_seconds"] = *patch.StopHoldSeconds
	}
	if len(fields) > 0 {
		if err := dbtx.From(ctx, s.db).Model(&model.APIToken{}).
			Where("id = ? AND user_id = ?", tokenID, userID).
			Updates(fields).Error; err != nil {
			return nil, fmt.Errorf("failed to update api token policy: %w", err)
		}
	}
	return s.GetAPITokenByID(ctx, userID, tokenID)
}

// RevokeAPITokenByID 吊销属主的一条未吊销 Token：带条件更新，只对
// revoked_at IS NULL 的行生效。命中返回 true；行不存在、不属于该属主
// 或已吊销返回 false。
func (s *Store) RevokeAPITokenByID(ctx context.Context, userID, tokenID string, at time.Time) (bool, error) {
	result := dbtx.From(ctx, s.db).Model(&model.APIToken{}).
		Where("id = ? AND user_id = ? AND revoked_at IS NULL", tokenID, userID).
		Updates(map[string]any{"revoked_at": at})
	if err := result.Error; err != nil {
		return false, fmt.Errorf("failed to revoke api token: %w", err)
	}
	return result.RowsAffected > 0, nil
}

// RevokeValidAPITokensOf 吊销属主全部未吊销的 Token：管理员停用用户时
// 一并收走其 API 凭证（system-design 2.4），返回吊销的行数。hook 鉴权
// 本就每次查用户状态，这里的行级吊销是同一语义在数据上的落地。
func (s *Store) RevokeValidAPITokensOf(ctx context.Context, userID string, at time.Time) (int64, error) {
	result := dbtx.From(ctx, s.db).Model(&model.APIToken{}).
		Where("user_id = ? AND revoked_at IS NULL", userID).
		Updates(map[string]any{"revoked_at": at})
	if err := result.Error; err != nil {
		return 0, fmt.Errorf("failed to revoke api tokens of user: %w", err)
	}
	return result.RowsAffected, nil
}

// TouchAPITokenUsage 盖最近使用时间与地址：hook 鉴权成功后调用。
// 只动属主的这条记录。
func (s *Store) TouchAPITokenUsage(ctx context.Context, userID, tokenID string, at time.Time, ip string) error {
	result := dbtx.From(ctx, s.db).Model(&model.APIToken{}).
		Where("id = ? AND user_id = ?", tokenID, userID).
		Updates(map[string]any{"last_used_at": at, "last_used_ip": ip})
	if err := result.Error; err != nil {
		return fmt.Errorf("failed to touch api token usage: %w", err)
	}
	return nil
}
