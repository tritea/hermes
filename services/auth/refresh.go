package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/jwtauth"
	"git.podcode.net/podcode/hermes/services"
)

// Refresh 用 refresh token 换一对新令牌（system-design 3.7）：按散列查
// 登录记录，查不到就拒绝；查到但已吊销是被重放的旧 token——吊销整个登录族、
// 审计 auth.refresh_reuse 并发邮件提醒；查到且有效则签发新的令牌对，旧的
// 作废，有效期从现在重新起算（30 天滑动）。客户地址与浏览器标识
// 从 context 取（pkg/contextx，传输层入口写入），取不到就记空。
func (s *Service) Refresh(ctx context.Context, refreshToken string) (model.IssuedLogin, error) {
	if refreshToken == "" {
		return model.IssuedLogin{}, services.ValidationError([]model.FieldIssue{{Field: "refresh_token", Rule: "required"}})
	}
	session, err := s.sessions.GetLoginSessionByRefreshHash(ctx, crypto.HashToken(refreshToken))
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return model.IssuedLogin{}, authRejected()
		}
		return model.IssuedLogin{}, fmt.Errorf("failed to load login session: %w", err)
	}
	if session.RevokedAt != nil {
		return model.IssuedLogin{}, s.revokeFamilyOnReuse(ctx, session)
	}
	if !session.ExpiresAt.After(s.nowAt()) {
		return model.IssuedLogin{}, authRejected() // 30 天没续期，整条登录过期
	}
	user, err := s.users.GetUserByID(ctx, session.UserID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return model.IssuedLogin{}, authRejected()
		}
		return model.IssuedLogin{}, fmt.Errorf("failed to load user: %w", err)
	}
	if user.Status != model.UserStatusActive {
		return model.IssuedLogin{}, services.NewError(401, model.CodeAccountDisabled, "账号已被停用")
	}
	var issued model.IssuedLogin
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		var err error
		issued, err = s.rotateInTx(ctx, session, user)
		return err
	})
	if err != nil {
		return model.IssuedLogin{}, fmt.Errorf("failed to rotate refresh token: %w", err)
	}
	return issued, nil
}

// rotateInTx 吊销旧记录（原因 rotated）并落新记录：同一个族、新的散列，
// created_at 沿用族的起始时间（登录列表里仍是这次的登录时间），
// last_seen_at 与有效期从现在重新起算（30 天滑动）。
func (s *Service) rotateInTx(ctx context.Context, old *model.LoginSession, user *model.User) (model.IssuedLogin, error) {
	now := s.nowAt()
	ip, userAgent := contextx.IP(ctx), contextx.UserAgent(ctx)
	if _, err := s.sessions.RevokeLoginSessionByID(ctx, old.UserID, old.ID, model.SessionRevokeRotated, now); err != nil {
		return model.IssuedLogin{}, err
	}
	plain, refreshHash, err := crypto.NewToken(32)
	if err != nil {
		return model.IssuedLogin{}, err
	}
	next := &model.LoginSession{
		ID:          newID(),
		UserID:      old.UserID,
		FamilyID:    old.FamilyID,
		RefreshHash: refreshHash,
		UserAgent:   userAgent,
		IP:          ip,
		LastSeenAt:  now,
		ExpiresAt:   now.Add(s.refreshTTL),
		// 同一登录族内保持邮箱安全验证的解锁态：原样带过去，不延长到
		// 新的到期时间——到期后仍然要重新验证。
		StepUpVerifiedUntil: old.StepUpVerifiedUntil,
		CreatedAt:           old.CreatedAt,
	}
	if err := s.sessions.CreateLoginSession(ctx, next); err != nil {
		return model.IssuedLogin{}, err
	}
	access, err := jwtauth.IssueAccess(s.jwtSecret, old.UserID, next.ID, now, s.accessTTL)
	if err != nil {
		return model.IssuedLogin{}, err
	}
	settings, err := s.users.GetSettingsByUserID(ctx, old.UserID)
	if err != nil {
		return model.IssuedLogin{}, err
	}
	return model.IssuedLogin{
		AccessToken:  access,
		RefreshToken: plain,
		ExpiresIn:    int64(s.accessTTL / time.Second),
		User:         *user,
		Settings:     *settings,
	}, nil
}

// revokeFamilyOnReuse 处理重放：吊销整个登录族、审计 auth.refresh_reuse，
// 然后给用户发提醒邮件（发信失败只进日志）。回应仍是 401 unauthorized，
// 不向重放者泄露检测细节。
func (s *Service) revokeFamilyOnReuse(ctx context.Context, session *model.LoginSession) error {
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if _, err := s.sessions.RevokeLoginSessionsOfFamily(ctx, session.UserID, session.FamilyID, model.SessionRevokeRefreshReuse, s.nowAt()); err != nil {
			return err
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, session.UserID, model.AuditAuthRefreshReuse, session.UserID, map[string]any{
			"family_id":  session.FamilyID,
			"session_id": session.ID,
		}))
	})
	if err != nil {
		return fmt.Errorf("failed to revoke family on refresh reuse: %w", err)
	}
	if user, err := s.users.GetUserByID(ctx, session.UserID); err == nil {
		s.sendReuseNotice(ctx, user.Email)
	} else {
		s.log.Error("failed to load user for reuse notice", "err", err)
	}
	return authRejected()
}
