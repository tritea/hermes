package auth

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// ChangePassword 校验当前口令、落新口令，并吊销除当前登录以外的全部登录
// （system-design 3.7），审计 auth.password_changed。当前口令不对与
// 新口令不合法都返回 400 validation_failed，details 里列出字段。
func (s *Service) ChangePassword(ctx context.Context, userID, sessionID, currentPassword, newPassword string) error {
	user, err := s.users.GetUserByID(ctx, userID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return authRejected()
		}
		return fmt.Errorf("failed to load user: %w", err)
	}
	matched, err := s.hasher.Verify(currentPassword, user.PasswordHash)
	if err != nil {
		s.log.Error("failed to verify password hash", "err", err)
		return services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	if !matched {
		return services.ValidationError([]model.FieldIssue{{Field: "current_password", Rule: "mismatch"}})
	}
	if issues := model.ValidatePassword(newPassword, user.Email); len(issues) > 0 {
		return services.ValidationError(renamePasswordIssues(issues))
	}
	hash, err := s.hasher.Hash(newPassword)
	if err != nil {
		s.log.Error("failed to hash password", "err", err)
		return services.NewError(500, model.CodeInternal, "服务暂不可用，请稍后再试")
	}
	now := s.nowAt()
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.users.UpdateUserPasswordByID(ctx, userID, hash, now); err != nil {
			return err
		}
		if _, err := s.sessions.RevokeLoginSessionsOf(ctx, userID, sessionID, model.SessionRevokePasswordChange, now); err != nil {
			return err
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, userID, model.AuditAuthPasswordChanged, userID, nil))
	})
	if err != nil {
		return fmt.Errorf("failed to change password: %w", err)
	}
	return nil
}

// renamePasswordIssues 把口令规则的问题字段从 password 改名为本接口的
// new_password，details 与请求字段名一致。
func renamePasswordIssues(issues []model.FieldIssue) []model.FieldIssue {
	out := make([]model.FieldIssue, len(issues))
	for i, issue := range issues {
		out[i] = model.FieldIssue{Field: "new_password", Rule: issue.Rule}
	}
	return out
}
