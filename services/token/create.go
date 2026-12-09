package token

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/services"
)

// errNotFound 是撤销路径的内部分支信号：目标行不存在、不属于该属主或
// 并发下已被吊销，统一按 404 回应（api.md 第 1 节）。
var errNotFound = errors.New("api token not found")

// errQuotaExceeded 表示有效 Token 数已达上限，按 409 conflict 回应。
var errQuotaExceeded = errors.New("api token quota exceeded")

// CreateInput 是创建一条 Token 的输入：名称必填，值守策略与用途可选。
// WatchMode 缺省 false；EventPolicy 缺省全部接入；StopHoldSeconds 缺省 300；
// Purpose 缺省 hooks（本机上报），agent 是远程代理接入（票 01、ADR-0013）。
type CreateInput struct {
	Name            string
	Purpose         string
	WatchMode       *bool
	EventPolicy     map[string]bool
	StopHoldSeconds *int
}

// Create 为属主创建一条 API Token：名称与值守策略先过入口规则，有效数量
// 守卫与落库、审计在同一个事务里完成。明文只在返回值里出现这一次，服务端
// 只存 secret 的散列（api.md 第 6 节）。客户地址从 context 取
// （pkg/contextx），进审计记录。
func (s *Service) Create(ctx context.Context, userID string, in CreateInput) (model.IssuedAPIToken, error) {
	if issues := model.ValidateAPITokenName(in.Name); len(issues) > 0 {
		return model.IssuedAPIToken{}, services.ValidationError(issues)
	}
	if issues := model.ValidateAPITokenPurpose(in.Purpose); len(issues) > 0 {
		return model.IssuedAPIToken{}, services.ValidationError(issues)
	}
	// purpose 区分凭证能走的通道：缺省 hooks，词汇封闭（只增不改）。
	purpose := in.Purpose
	if purpose == "" {
		purpose = model.APITokenPurposeHooks
	}
	watchMode, policyJSON, holdSeconds, issues := resolveCreatePolicy(in)
	if len(issues) > 0 {
		return model.IssuedAPIToken{}, services.ValidationError(issues)
	}
	var issued model.IssuedAPIToken
	limit := model.APITokenMaxPerUser
	err := s.tx.WithinTx(ctx, func(ctx context.Context) error {
		var err error
		limit, err = s.tokenLimit(ctx, userID)
		if err != nil {
			return err
		}
		now := s.nowAt()
		count, err := s.tokens.CountValidAPITokensByUser(ctx, userID, now)
		if err != nil {
			return err
		}
		if count >= int64(limit) {
			return errQuotaExceeded
		}
		plain, publicID, secretHash, err := crypto.NewAPIToken()
		if err != nil {
			return err
		}
		tok := &model.APIToken{
			ID:              newID(),
			UserID:          userID,
			Name:            in.Name,
			PublicID:        publicID,
			SecretHash:      secretHash,
			Purpose:         purpose,
			WatchMode:       watchMode,
			EventPolicy:     policyJSON,
			StopHoldSeconds: holdSeconds,
			CreatedAt:       now,
		}
		if err := s.tokens.CreateAPIToken(ctx, tok); err != nil {
			return err
		}
		meta := map[string]any{
			"name":              in.Name,
			"purpose":           tok.Purpose,
			"watch_mode":        tok.WatchMode,
			"stop_hold_seconds": tok.StopHoldSeconds,
		}
		if err := s.audit.Record(ctx, s.newAuditEntry(ctx, userID, model.AuditTokenCreated, tok.ID, meta)); err != nil {
			return err
		}
		issued = model.IssuedAPIToken{Token: *tok, Plaintext: plain}
		return nil
	})
	if err != nil {
		if errors.Is(err, errQuotaExceeded) {
			return model.IssuedAPIToken{}, services.NewError(409, model.CodeConflict,
				fmt.Sprintf("有效 Token 已达上限（%d 个），请先撤销不再使用的", limit))
		}
		return model.IssuedAPIToken{}, fmt.Errorf("failed to create api token: %w", err)
	}
	return issued, nil
}

// tokenLimit 返回属主的有效 Token 数上限：管理员可以为单个用户下调
// 额度（users.quota_max_tokens，空表示用默认值，system-design 1.1）。
func (s *Service) tokenLimit(ctx context.Context, userID string) (int, error) {
	user, err := s.users.GetUserByID(ctx, userID)
	if err != nil {
		return 0, fmt.Errorf("failed to load user: %w", err)
	}
	if user.QuotaMaxTokens != nil && *user.QuotaMaxTokens >= 0 {
		return *user.QuotaMaxTokens, nil
	}
	return model.APITokenMaxPerUser, nil
}
