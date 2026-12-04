package auth

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/jwtauth"
	"git.podcode.net/podcode/hermes/services"
)

// authRejected 构造 401 unauthorized：凭证无效、过期、所属登录被吊销或
// 用户已停用都走这一条回应，不向调用方区分细节。
func authRejected() *services.Error {
	return services.NewError(401, model.CodeUnauthorized, "凭证无效或已过期")
}

// Authenticate 校验 Access Token：JWT 签名与过期、所属登录未吊销未过期、
// 用户仍然有效，任何一步不过都返回 401 unauthorized（system-design 3.7）：
// 吊销或停用之后，已签发的 token 立即失效。返回属主与所属登录 ID。
func (s *Service) Authenticate(ctx context.Context, accessToken string) (*model.User, string, error) {
	claims, err := jwtauth.VerifyAccess(s.jwtSecret, accessToken, s.nowAt())
	if err != nil {
		return nil, "", authRejected()
	}
	session, err := s.sessions.GetLoginSessionByID(ctx, claims.UserID, claims.SessionID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, "", authRejected()
		}
		return nil, "", fmt.Errorf("failed to load login session: %w", err)
	}
	now := s.nowAt()
	if session.RevokedAt != nil {
		return nil, "", authRejected()
	}
	if !session.ExpiresAt.After(now) {
		return nil, "", authRejected() // 30 天没有续期，整条登录过期
	}
	user, err := s.users.GetUserByID(ctx, claims.UserID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, "", authRejected()
		}
		return nil, "", fmt.Errorf("failed to load user: %w", err)
	}
	if user.Status != model.UserStatusActive {
		return nil, "", authRejected()
	}
	return user, session.ID, nil
}
