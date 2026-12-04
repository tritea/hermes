// users.go：管理员用户域的用例（api.md 第 11 节）：列表、启停与额度。
package admin

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// 列表分页的默认与上限（api.md 第 1 节列表约定）。
const (
	listDefaultPage  = 1
	listDefaultLimit = 20
	listMaxLimit     = 100
)

// ListUsersInput 是用户列表的查询参数。
type ListUsersInput struct {
	Q      string
	Status string
	Page   int
	Limit  int
}

// ListUsers 分页返回用户视图（api.md 第 11 节 GET /admin/users）：
// status 过滤取封闭词汇，q 按邮箱子串。返回条目与总数。
func (s *Service) ListUsers(ctx context.Context, in ListUsersInput) ([]model.AdminUserView, int64, error) {
	if in.Status != "" && !model.IsValidUserStatus(in.Status) {
		return nil, 0, services.ValidationError([]model.FieldIssue{{Field: "status", Rule: "oneof"}})
	}
	if in.Page < 1 {
		in.Page = listDefaultPage
	}
	if in.Limit < 1 || in.Limit > listMaxLimit {
		in.Limit = listDefaultLimit
	}
	return s.admins.ListUserViews(ctx, model.AdminUserFilter{
		Q:      in.Q,
		Status: in.Status,
		Page:   in.Page,
		Limit:  in.Limit,
	})
}

// SetStatusInput 是启停用户的输入。
type SetStatusInput struct {
	Status string // active | disabled（pending 不在可设词汇内）
	Via    string // 审计 meta 里的来源：cli | http
}

// SetUserStatus 启用或停用用户（api.md 第 11 节 PATCH /admin/users/{id}）。
// 守卫与级联（ADR-0005、system-design 2.4）：
//   - 不能停用自己（operatorID 为空表示命令行，没有“自己”可停）；
//   - 不能停用最后一个状态为 active 的管理员；
//   - 停用即全部登录下线、全部 API Token 吊销，挂起的调用立即回空回应
//     （请求转 abandoned）。启用只改状态。
//
// 幂等：目标已是该状态就不改库，也不写审计。
func (s *Service) SetUserStatus(ctx context.Context, operatorID, targetUserID string, in SetStatusInput) (*model.AdminUserView, error) {
	if !model.IsValidUserStatus(in.Status) || in.Status == model.UserStatusPending {
		return nil, services.ValidationError([]model.FieldIssue{{Field: "status", Rule: "oneof"}})
	}
	user, err := s.users.GetUserByID(ctx, targetUserID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, services.NewError(404, model.CodeNotFound, "用户不存在")
		}
		return nil, fmt.Errorf("failed to load target user: %w", err)
	}
	if user.Status == in.Status {
		return s.admins.GetUserView(ctx, targetUserID) // 幂等：已是目标状态
	}
	if in.Status == model.UserStatusDisabled {
		if operatorID != "" && operatorID == user.ID {
			return nil, services.NewError(409, model.CodeConflict, "不能停用自己")
		}
		if user.Role == model.UserRoleAdmin {
			count, err := s.users.CountActiveAdmins(ctx)
			if err != nil {
				return nil, fmt.Errorf("failed to count active admins: %w", err)
			}
			if count <= 1 {
				return nil, errLastAdmin()
			}
		}
	}
	now := s.clock.Now()
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.users.SetUserStatusByID(ctx, user.ID, in.Status, now); err != nil {
			return err
		}
		if in.Status == model.UserStatusDisabled {
			// 停用级联（system-design 2.4）：全部登录下线、全部 Token 吊销。
			// hook 鉴权本就每次查用户状态，这里的行级吊销是同一语义在
			// 数据上的落地；挂起的调用在事务提交后由 ShedForDisabledUser
			// 逐条唤醒回空回应（先落库后发布的协作契约）。
			if _, err := s.users.RevokeLoginSessionsOf(ctx, user.ID, "", model.SessionRevokeUserDisabled, now); err != nil {
				return fmt.Errorf("failed to revoke login sessions: %w", err)
			}
			if _, err := s.tokens.RevokeValidAPITokensOf(ctx, user.ID, now); err != nil {
				return fmt.Errorf("failed to revoke api tokens: %w", err)
			}
		}
		action := model.AuditUserEnabled
		if in.Status == model.UserStatusDisabled {
			action = model.AuditUserDisabled
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, operatorID, action, model.AuditTargetUser, user.ID,
			map[string]any{"status": in.Status, "via": in.Via}))
	})
	if err != nil {
		return nil, err
	}
	// 挂起收尾在事务提交后：发布要落在行可见之后（userfeed 的协作契约）。
	if in.Status == model.UserStatusDisabled {
		if _, err := s.requests.ShedForDisabledUser(ctx, user.ID); err != nil {
			s.log.Warn("failed to shed holds on disable", "user_id", user.ID, "err", err)
		}
	}
	return s.admins.GetUserView(ctx, user.ID)
}

// errLastAdmin 构造“最后一个 active 管理员”的 409 冲突错误。
func errLastAdmin() error {
	return services.NewError(409, model.CodeConflict, "不能停用最后一个处于 active 状态的管理员")
}

// QuotaValue 是一个额度键的三态：不动 / 落值 / 清空（跟全局默认）。
type QuotaValue struct {
	Set   bool
	Clear bool
	Value int
}

// PatchQuotaInput 是额度调整：只带要改的键（api.md 第 11 节 quota 接口）。
// 键缺席 = 不动；显式 null = 清空覆盖（跟全局默认）；数值 = 落值。
// 管理员只能下调，不能超过部署默认值。
type PatchQuotaInput struct {
	MaxTokens *QuotaValue
	MaxHolds  *QuotaValue
}

// PatchQuota 调整属主的额度覆盖（api.md 第 11 节 PATCH /admin/users/{id}/quota）：
// 逐项校验范围（0 到部署默认值），全部合法才落库，写一条 admin.quota_changed
// 审计。非法值 400 validation_failed，details 列出字段；任何字段都不给也 400。
func (s *Service) PatchQuota(ctx context.Context, operatorID, targetUserID string, in PatchQuotaInput) (*model.AdminUserView, error) {
	if in.MaxTokens == nil && in.MaxHolds == nil {
		return nil, services.ValidationError([]model.FieldIssue{{Field: "quota", Rule: "required"}})
	}
	var issues []model.FieldIssue
	if in.MaxTokens != nil {
		if in.MaxTokens.Set && (in.MaxTokens.Value < 0 || int64(in.MaxTokens.Value) > QuotaMaxTokensRangeMax) {
			issues = append(issues, model.FieldIssue{Field: "max_tokens", Rule: "range"})
		}
	}
	if in.MaxHolds != nil {
		if in.MaxHolds.Set && (in.MaxHolds.Value < 0 || int64(in.MaxHolds.Value) > QuotaMaxHoldsRangeMax) {
			issues = append(issues, model.FieldIssue{Field: "max_holds", Rule: "range"})
		}
	}
	if len(issues) > 0 {
		return nil, services.ValidationError(issues)
	}
	user, err := s.users.GetUserByID(ctx, targetUserID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, services.NewError(404, model.CodeNotFound, "用户不存在")
		}
		return nil, fmt.Errorf("failed to load target user: %w", err)
	}
	now := s.clock.Now()
	patch := quotaPatchOf(in)
	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.users.UpdateQuotaByID(ctx, user.ID, patch, now); err != nil {
			return err
		}
		return s.audit.Record(ctx, s.newAuditEntry(ctx, operatorID, model.AuditAdminQuotaChanged, model.AuditTargetUser, user.ID,
			quotaMeta(in)))
	})
	if err != nil {
		return nil, err
	}
	return s.admins.GetUserView(ctx, user.ID)
}

// quotaPatchOf 把输入收敛成仓储的 patch（Set 与 Clear 已由入口保证互斥）。
func quotaPatchOf(in PatchQuotaInput) model.QuotaPatch {
	var patch model.QuotaPatch
	if in.MaxTokens != nil {
		if in.MaxTokens.Set {
			value := in.MaxTokens.Value
			patch.MaxTokens = &value
		} else {
			patch.ClearMaxTokens = true
		}
	}
	if in.MaxHolds != nil {
		if in.MaxHolds.Set {
			value := in.MaxHolds.Value
			patch.MaxHolds = &value
		} else {
			patch.ClearMaxHolds = true
		}
	}
	return patch
}

// quotaMeta 拼 admin.quota_changed 审计的 meta：本次调整后的额度
// （清空记 null——跟全局默认）。
func quotaMeta(in PatchQuotaInput) map[string]any {
	meta := map[string]any{}
	if in.MaxTokens != nil {
		if in.MaxTokens.Set {
			meta["max_tokens"] = in.MaxTokens.Value
		} else {
			meta["max_tokens"] = nil
		}
	}
	if in.MaxHolds != nil {
		if in.MaxHolds.Set {
			meta["max_holds"] = in.MaxHolds.Value
		} else {
			meta["max_holds"] = nil
		}
	}
	return meta
}

// 额度的取值范围（system-design 第 6 节）：管理员只能下调，不能超过
// 部署默认值。0 是合法值（一个都不给）。
const (
	// QuotaMaxTokensRangeMax 是每用户 Token 数上限的调整上界（部署默认 20）。
	QuotaMaxTokensRangeMax = int64(model.APITokenMaxPerUser)
	// QuotaMaxHoldsRangeMax 是每用户挂起上限的调整上界（部署默认 30）。
	QuotaMaxHoldsRangeMax = int64(30)
)

// FindUserByEmail 按邮箱定位用户（命令行的 set-status 按邮箱找目标；
// HTTP 接口按路径里的 ID）。未知邮箱 404。
func (s *Service) FindUserByEmail(ctx context.Context, email string) (*model.AdminUserView, error) {
	u, err := s.users.GetUserByEmail(ctx, model.NormalizeEmail(email))
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, services.NewError(404, model.CodeNotFound, "用户不存在")
		}
		return nil, fmt.Errorf("failed to load user by email: %w", err)
	}
	return s.admins.GetUserView(ctx, u.ID)
}
