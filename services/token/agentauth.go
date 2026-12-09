// 代理通道的 Token 鉴权（票 01、ADR-0013）：VerifyAgentToken 与 hook 鉴权
// 同一校验链，但只认 purpose=agent 的 Token。互斥的另一半：hook Token 不得
// 连代理通道，代理 Token 不得上报 hook 事件（api.md 第 3 节）。
package token

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/services"
)

// agentRejected 构造代理通道的 401：格式不对、查不到、已吊销、已过期、
// 用途不对或用户已停用都走这一条回应，与 hookRejected 同形，不区分细节。
func agentRejected() *services.Error {
	return services.NewError(401, model.CodeUnauthorized, "凭证无效或已过期")
}

// VerifyAgentToken 校验 hermes_ 凭证能否连代理通道（WS 首帧认证调用），
// 返回记录供注册表与消息归属使用。校验顺序与 VerifyHookToken 相同：
// 格式 → 按 public_id 查库 → 吊销/过期 → 散列常量时间比较 → 用途必须是
// agent → 用户仍然有效（system-design 2.4：停用用户的 Token 立即失效）。
// 成功后把最近使用时间与地址盖上：时间取业务时钟，地址从 context 取
// （pkg/contextx）；盖失败只进日志，不拦住一次本已合法的接入。
func (s *Service) VerifyAgentToken(ctx context.Context, plain string) (model.APIToken, error) {
	publicID, secret, err := crypto.SplitAPIToken(plain)
	if err != nil {
		return model.APIToken{}, agentRejected()
	}
	tok, err := s.tokens.GetAPITokenByPublicID(ctx, publicID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return model.APIToken{}, agentRejected()
		}
		return model.APIToken{}, fmt.Errorf("failed to load api token by public id: %w", err)
	}
	now := s.nowAt()
	if !tok.IsAPITokenValid(now) {
		return model.APIToken{}, agentRejected()
	}
	// 先验 secret 再判用途（与 VerifyHookToken 同一理由）：用途是拥有正确
	// secret 的人才有权知道的属性，不给只拿到 public_id 的人探测的通道。
	if !crypto.VerifyAPITokenSecret(secret, tok.SecretHash) {
		return model.APIToken{}, agentRejected()
	}
	if tok.Purpose != model.APITokenPurposeAgent {
		return model.APIToken{}, agentRejected()
	}
	user, err := s.users.GetUserByID(ctx, tok.UserID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return model.APIToken{}, agentRejected()
		}
		return model.APIToken{}, fmt.Errorf("failed to load user: %w", err)
	}
	if user.Status != model.UserStatusActive {
		return model.APIToken{}, agentRejected()
	}
	if err := s.tokens.TouchAPITokenUsage(ctx, tok.UserID, tok.ID, now, contextx.IP(ctx)); err != nil {
		s.log.Warn("failed to stamp api token usage", "token_id", tok.ID, "err", err)
	}
	return *tok, nil
}
