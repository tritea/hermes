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

// CreateEmailCode 插入一条验证码记录。只存散列，不存明文。
func (s *Store) CreateEmailCode(ctx context.Context, code *model.EmailCode) error {
	if err := dbtx.From(ctx, s.db).Create(code).Error; err != nil {
		return fmt.Errorf("failed to create email code: %w", err)
	}
	return nil
}

// LatestEmailCodeByUser 取该用户指定用途最近一条验证码；一条都没有返回
// model.ErrNotFound。验证、重发的冷却与次数判断都以最近一条为准。
// WHY 必须带 purpose：注册激活码与高危操作二次验证码共用 email_codes，
// 不按用途过滤会让两套流程互相消费、互相顶掉（票 26）。
func (s *Store) LatestEmailCodeByUser(ctx context.Context, userID, purpose string) (*model.EmailCode, error) {
	var code model.EmailCode
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND purpose = ?", userID, purpose).
		Order("created_at DESC").
		First(&code).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("用户 %s 没有用途 %s 的验证码: %w", userID, purpose, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get latest email code: %w", err)
	}
	return &code, nil
}

// LatestStepUpCodeOfSession 取某个登录会话指定用途最近一条验证码；一条都
// 没有返回 model.ErrNotFound。二次验证码绑定登录会话，换会话即不可用。
func (s *Store) LatestStepUpCodeOfSession(ctx context.Context, userID, loginSessionID, purpose string) (*model.EmailCode, error) {
	var code model.EmailCode
	err := dbtx.From(ctx, s.db).
		Where("user_id = ? AND login_session_id = ? AND purpose = ?", userID, loginSessionID, purpose).
		Order("created_at DESC").
		First(&code).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("用户 %s 的登录 %s 没有用途 %s 的验证码: %w",
			userID, loginSessionID, purpose, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get latest session email code: %w", err)
	}
	return &code, nil
}

// CountEmailCodesCreatedSince 统计用户在 since 以后创建、指定用途的验证码
// 条数，供“每天 5 次”的重发上限使用。
func (s *Store) CountEmailCodesCreatedSince(ctx context.Context, userID, purpose string, since time.Time) (int64, error) {
	var count int64
	if err := dbtx.From(ctx, s.db).Model(&model.EmailCode{}).
		Where("user_id = ? AND purpose = ? AND created_at >= ?", userID, purpose, since).
		Count(&count).Error; err != nil {
		return 0, fmt.Errorf("failed to count email codes: %w", err)
	}
	return count, nil
}

// ConsumeEmailCodeByID 一次性地消费指定用途的验证码：只对未消费的记录
// 生效，条件未命中返回 false（并发下已被消费，或用途不符）。
func (s *Store) ConsumeEmailCodeByID(ctx context.Context, userID, codeID, purpose string, now time.Time) (bool, error) {
	result := dbtx.From(ctx, s.db).Model(&model.EmailCode{}).
		Where("id = ? AND user_id = ? AND purpose = ? AND consumed_at IS NULL", codeID, userID, purpose).
		Update("consumed_at", now)
	if err := result.Error; err != nil {
		return false, fmt.Errorf("failed to consume email code: %w", err)
	}
	return result.RowsAffected > 0, nil
}

// BumpEmailCodeAttempts 把指定用途验证码的错误尝试次数加一，返回加一后的
// 值。计数是单调的咨询性数字：先更新再回读，两步之间没有原子性要求。
func (s *Store) BumpEmailCodeAttempts(ctx context.Context, userID, codeID, purpose string) (int, error) {
	handle := dbtx.From(ctx, s.db)
	if err := handle.Model(&model.EmailCode{}).
		Where("id = ? AND user_id = ? AND purpose = ?", codeID, userID, purpose).
		Update("attempts", gorm.Expr("attempts + 1")).Error; err != nil {
		return 0, fmt.Errorf("failed to bump email code attempts: %w", err)
	}
	var code model.EmailCode
	if err := handle.Select("attempts").
		Where("id = ? AND user_id = ? AND purpose = ?", codeID, userID, purpose).
		First(&code).Error; err != nil {
		return 0, fmt.Errorf("failed to reload email code attempts: %w", err)
	}
	return code.Attempts, nil
}

// ConsumeEmailCodesOf 把该用户指定用途全部未消费的验证码作废
// （重发时旧码立即失效）。
func (s *Store) ConsumeEmailCodesOf(ctx context.Context, userID, purpose string, now time.Time) error {
	if err := dbtx.From(ctx, s.db).Model(&model.EmailCode{}).
		Where("user_id = ? AND purpose = ? AND consumed_at IS NULL", userID, purpose).
		Update("consumed_at", now).Error; err != nil {
		return fmt.Errorf("failed to invalidate email codes: %w", err)
	}
	return nil
}

// ConsumeEmailCodesOfSession 作废某个登录会话指定用途全部未消费的验证码：
// 同一会话重复发二次验证码时旧码立即失效，不影响其它会话或注册验证码。
func (s *Store) ConsumeEmailCodesOfSession(ctx context.Context, userID, loginSessionID, purpose string, now time.Time) error {
	if err := dbtx.From(ctx, s.db).Model(&model.EmailCode{}).
		Where("user_id = ? AND login_session_id = ? AND purpose = ? AND consumed_at IS NULL",
			userID, loginSessionID, purpose).
		Update("consumed_at", now).Error; err != nil {
		return fmt.Errorf("failed to invalidate session email codes: %w", err)
	}
	return nil
}
