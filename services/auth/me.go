package auth

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
)

// CurrentUser 返回当前登录用户的用户与设置（GET /auth/me 的数据源）。
func (s *Service) CurrentUser(ctx context.Context, userID string) (*model.User, *model.UserSettings, error) {
	user, err := s.users.GetUserByID(ctx, userID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, nil, authRejected()
		}
		return nil, nil, fmt.Errorf("failed to load user: %w", err)
	}
	settings, err := s.users.GetSettingsByUserID(ctx, userID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load settings: %w", err)
	}
	return user, settings, nil
}
