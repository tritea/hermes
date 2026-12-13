package auth

import (
	"context"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/jwtauth"
)

// newID 生成 UUIDv7；熵不足时退回 v4。
func newID() string {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	return id.String()
}

// IssueLogin 为用户创建一条登录记录并签发一对令牌。它满足
// services/account.LoginIssuer：验证邮箱通过后的直接登录走这里，
// 与调用方的事务同流（context 传播）。客户地址与浏览器标识从 context
// 取（pkg/contextx）。本方法自己不审计——调用方在同一事务里写各自的审计动作。
func (s *Service) IssueLogin(ctx context.Context, u *model.User) (model.IssuedLogin, error) {
	var issued model.IssuedLogin
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		var err error
		issued, err = s.issueLoginInTx(ctx, u)
		return err
	})
	if err != nil {
		return model.IssuedLogin{}, err
	}
	return issued, nil
}

// issueLoginInTx 在（可能已有的）事务里落登录记录并签发令牌：
// 新登录自成一个登录族，续期轮换沿用族 ID（refresh.go）。
func (s *Service) issueLoginInTx(ctx context.Context, u *model.User) (model.IssuedLogin, error) {
	issued, _, err := s.issueLoginWithSessionInTx(ctx, u, nil)
	return issued, err
}

// issueLoginWithSessionInTx 与 issueLoginInTx 相同，但额外返回新登录会话
// ID，并允许把票 26 的高危操作解锁态直接写进这条新登录（异地登录验证
// 通过时邮箱刚刚验证过，不再重复要码）。
func (s *Service) issueLoginWithSessionInTx(ctx context.Context, u *model.User, stepUpUntil *time.Time) (model.IssuedLogin, string, error) {
	ip, userAgent := contextx.IP(ctx), contextx.UserAgent(ctx)
	now := s.nowAt()
	plain, refreshHash, err := crypto.NewToken(32)
	if err != nil {
		return model.IssuedLogin{}, "", err
	}
	sessionID := newID()
	session := &model.LoginSession{
		ID:                  sessionID,
		UserID:              u.ID,
		FamilyID:            sessionID, // 新登录自成一个登录族；续期轮换沿用族 ID
		RefreshHash:         refreshHash,
		UserAgent:           userAgent,
		IP:                  ip,
		LastSeenAt:          now,
		ExpiresAt:           now.Add(s.refreshTTL),
		StepUpVerifiedUntil: stepUpUntil,
		CreatedAt:           now,
	}
	if err := s.sessions.CreateLoginSession(ctx, session); err != nil {
		return model.IssuedLogin{}, "", err
	}
	access, err := jwtauth.IssueAccess(s.jwtSecret, u.ID, sessionID, now, s.accessTTL)
	if err != nil {
		return model.IssuedLogin{}, "", err
	}
	settings, err := s.users.GetSettingsByUserID(ctx, u.ID)
	if err != nil {
		return model.IssuedLogin{}, "", err
	}
	return model.IssuedLogin{
		AccessToken:  access,
		RefreshToken: plain,
		ExpiresIn:    int64(s.accessTTL / time.Second),
		User:         *u,
		Settings:     *settings,
	}, sessionID, nil
}
