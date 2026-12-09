package token

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/services"
)

// hookRejected 构造 hook 上报的 401 unauthorized：格式不对、查不到、
// 已吊销、已过期、用途不对或用户已停用都走这一条回应，不区分细节。
func hookRejected() *services.Error {
	return services.NewError(401, model.CodeUnauthorized, "凭证无效或已过期")
}

// VerifyHookToken 校验 hermes_ 凭证能否上报 hook 事件，返回记录供
// 入口记录与挂起上限使用（工单 06 的 hook 接收接口复用这个助手；
// 消费侧接口按架构规则由使用它的 transports/http 自己定义）。
//
// 校验顺序：格式 → 按 public_id 查库 → 吊销/过期/用途 → 散列常量时间
// 比较 → 用户仍然有效（system-design 2.4：停用用户的 Token 立即失效）。
// 每次都查库，撤销才能立即生效。成功后把最近使用时间与地址盖上：
// 时间取业务时钟，地址从 context 取（pkg/contextx）；盖失败只进日志，
// 不拦住一次本已合法的上报。
func (s *Service) VerifyHookToken(ctx context.Context, plain string) (model.APIToken, error) {
	publicID, secret, err := crypto.SplitAPIToken(plain)
	if err != nil {
		return model.APIToken{}, hookRejected()
	}
	tok, err := s.tokens.GetAPITokenByPublicID(ctx, publicID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return model.APIToken{}, hookRejected()
		}
		return model.APIToken{}, fmt.Errorf("failed to load api token by public id: %w", err)
	}
	now := s.nowAt()
	if !tok.IsAPITokenValid(now) {
		return model.APIToken{}, hookRejected()
	}
	// 先验 secret 再判用途：用途是拥有正确 secret 的人才有权知道的属性，
	// 不给只拿到 public_id 的人探测“这条凭证是不是代理 Token”的通道。
	if !crypto.VerifyAPITokenSecret(secret, tok.SecretHash) {
		return model.APIToken{}, hookRejected()
	}
	if tok.Purpose == model.APITokenPurposeAgent {
		// 互斥（票 01）：代理 Token 只能连代理通道，不得上报 hook 事件。
		// 凭证本身合法，按 403 forbidden 拒绝（api.md 第 3 节）。
		return model.APIToken{}, services.NewError(http.StatusForbidden, model.CodeForbidden,
			"该 Token 用于代理通道，不能上报 hook 事件")
	}
	if tok.Purpose != model.APITokenPurposeHooks {
		return model.APIToken{}, hookRejected()
	}
	user, err := s.users.GetUserByID(ctx, tok.UserID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return model.APIToken{}, hookRejected()
		}
		return model.APIToken{}, fmt.Errorf("failed to load user: %w", err)
	}
	if user.Status != model.UserStatusActive {
		return model.APIToken{}, hookRejected()
	}
	if err := s.tokens.TouchAPITokenUsage(ctx, tok.UserID, tok.ID, now, contextx.IP(ctx)); err != nil {
		s.log.Warn("failed to stamp api token usage", "token_id", tok.ID, "err", err)
	}
	return *tok, nil
}
