package user

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// CreateLoginSession 插入一条登录记录：refresh token 的散列与所属登录族。
// 新登录自成新族；续期轮换落新行时沿用族 ID，旧行带轮换原因吊销。
func (s *Store) CreateLoginSession(ctx context.Context, session *model.LoginSession) error {
	if err := dbtx.From(ctx, s.db).Create(session).Error; err != nil {
		return fmt.Errorf("failed to create login session: %w", err)
	}
	return nil
}

// GetLoginSessionByRefreshHash 按散列查登录记录：续期与退出都以它定位。
// 查不到返回 model.ErrNotFound。refresh token 是全局随机值，先按散列定位，
// 属主检查在服务层继续（user_id 随行带出）。
func (s *Store) GetLoginSessionByRefreshHash(ctx context.Context, refreshHash string) (*model.LoginSession, error) {
	var session model.LoginSession
	err := dbtx.From(ctx, s.db).Where("refresh_hash = ?", refreshHash).First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("登录记录不存在: %w", model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get login session by refresh hash: %w", err)
	}
	return &session, nil
}

// GetLoginSessionByID 取属主下的一条登录记录；不存在或不属于该用户
// 都返回 model.ErrNotFound（不泄露资源是否存在，ADR-0006）。
func (s *Store) GetLoginSessionByID(ctx context.Context, userID, sessionID string) (*model.LoginSession, error) {
	var session model.LoginSession
	err := dbtx.From(ctx, s.db).
		Where("id = ? AND user_id = ?", sessionID, userID).
		First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("登录记录 %s 不存在: %w", sessionID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get login session by id: %w", err)
	}
	return &session, nil
}

// ListLoginSessionsByUser 列出属主仍在有效的登录（未吊销），新登录在前。
// 已吊销的行不再出现在登录列表里。
func (s *Store) ListLoginSessionsByUser(ctx context.Context, userID string) ([]model.LoginSession, error) {
	var sessions []model.LoginSession
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND revoked_at IS NULL", userID).
		Order("created_at DESC").
		Find(&sessions).Error
	if err != nil {
		return nil, fmt.Errorf("failed to list login sessions: %w", err)
	}
	return sessions, nil
}

// CountLoginSessionsByUserAgentSince 统计属主在 since 之后仍出现过的相同
// 浏览器标识登录记录（last_seen_at 随登录与轮换推进）：新设备判定用
// （system-design 3.7）。已吊销的记录也算——刚登出过的设备不是新设备。
func (s *Store) CountLoginSessionsByUserAgentSince(ctx context.Context, userID, userAgent string, since time.Time) (int64, error) {
	var count int64
	if err := dbtx.From(ctx, s.db).Model(&model.LoginSession{}).
		Where("user_id = ? AND user_agent = ? AND last_seen_at >= ?", userID, userAgent, since).
		Count(&count).Error; err != nil {
		return 0, fmt.Errorf("failed to count login sessions by user agent: %w", err)
	}
	return count, nil
}

// RevokeLoginSessionByID 吊销属主的一条未吊销登录：带条件更新，
// 只对 revoked_at IS NULL 的行生效。命中返回 true；行不存在、不属于该属主
// 或已吊销返回 false（并发下已被处理）。
func (s *Store) RevokeLoginSessionByID(ctx context.Context, userID, sessionID, reason string, now time.Time) (bool, error) {
	result := dbtx.From(ctx, s.db).Model(&model.LoginSession{}).
		Where("id = ? AND user_id = ? AND revoked_at IS NULL", sessionID, userID).
		Updates(map[string]any{"revoked_at": now, "revoke_reason": reason})
	if err := result.Error; err != nil {
		return false, fmt.Errorf("failed to revoke login session: %w", err)
	}
	return result.RowsAffected > 0, nil
}

// RevokeLoginSessionsOfFamily 吊销属主一个登录族里全部未吊销的登录，
// 返回吊销的行数。refresh token 被重放时整个族一起下线（system-design 3.7）。
func (s *Store) RevokeLoginSessionsOfFamily(ctx context.Context, userID, familyID, reason string, now time.Time) (int64, error) {
	result := dbtx.From(ctx, s.db).Model(&model.LoginSession{}).
		Where("user_id = ? AND family_id = ? AND revoked_at IS NULL", userID, familyID).
		Updates(map[string]any{"revoked_at": now, "revoke_reason": reason})
	if err := result.Error; err != nil {
		return 0, fmt.Errorf("failed to revoke login family: %w", err)
	}
	return result.RowsAffected, nil
}

// RevokeLoginSessionsOf 吊销属主除 keepSessionID 之外的全部未吊销登录：
// 改密码传当前登录保留它，重置密码传空串全下线。返回吊销的行数。
func (s *Store) RevokeLoginSessionsOf(ctx context.Context, userID, keepSessionID, reason string, now time.Time) (int64, error) {
	handle := dbtx.From(ctx, s.db).Model(&model.LoginSession{}).
		Where("user_id = ? AND revoked_at IS NULL", userID)
	if keepSessionID != "" {
		handle = handle.Where("id <> ?", keepSessionID)
	}
	result := handle.Updates(map[string]any{"revoked_at": now, "revoke_reason": reason})
	if err := result.Error; err != nil {
		return 0, fmt.Errorf("failed to revoke login sessions: %w", err)
	}
	return result.RowsAffected, nil
}
