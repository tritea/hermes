// 异地登录验证的挑战令牌（票 25）：HMAC 签名、短期有效、单次使用。
//
// 令牌绑定 user_id + 目标地区键/地名 + 客户端 IP，10 分钟有效。签名用
// JWT 密钥（服务端独有），客户端无法伪造或改写目标地区。成功验证后把
// 挑战的 jti 记进进程内 used 集合，同一挑战不能再用（进程重启清空——
// 挑战本身只有 10 分钟有效，可接受）。
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/contextx"
	"git.podcode.net/podcode/hermes/services"
)

// regionChallengePayload 是挑战令牌的正文。字段名取短、稳定，便于签名
// 与排查；exp 是 Unix 秒。
type regionChallengePayload struct {
	ID          string `json:"jti"`
	UserID      string `json:"uid"`
	RegionKey   string `json:"rk"`
	RegionLabel string `json:"rl"`
	IP          string `json:"ip"`
	ExpiresAt   int64  `json:"exp"`
}

// signRegionChallenge 生成 `<base64url(payload)>.<base64url(hmac)>`。
func (s *Service) signRegionChallenge(payload regionChallengePayload) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("failed to encode region challenge: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, s.jwtSecret)
	_, _ = mac.Write([]byte(encoded))
	signature := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encoded + "." + signature, nil
}

// parseRegionChallenge 校验签名、有效期与客户端 IP，返回挑战正文。
// 已成功使用过的挑战一律拒绝。
func (s *Service) parseRegionChallenge(ctx context.Context, token string) (regionChallengePayload, error) {
	encoded, signature, ok := strings.Cut(token, ".")
	if !ok || encoded == "" || signature == "" {
		return regionChallengePayload{}, regionChallengeInvalid("验证信息无效，请重新登录")
	}
	want, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil {
		return regionChallengePayload{}, regionChallengeInvalid("验证信息无效，请重新登录")
	}
	mac := hmac.New(sha256.New, s.jwtSecret)
	_, _ = mac.Write([]byte(encoded))
	if !hmac.Equal(mac.Sum(nil), want) {
		return regionChallengePayload{}, regionChallengeInvalid("验证信息无效，请重新登录")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return regionChallengePayload{}, regionChallengeInvalid("验证信息无效，请重新登录")
	}
	var payload regionChallengePayload
	if err := json.Unmarshal(raw, &payload); err != nil || payload.ID == "" || payload.UserID == "" {
		return regionChallengePayload{}, regionChallengeInvalid("验证信息无效，请重新登录")
	}
	now := s.nowAt()
	if now.Unix() >= payload.ExpiresAt {
		return regionChallengePayload{}, regionChallengeInvalid("验证信息已过期，请重新登录")
	}
	// 挑战绑定登录时的客户端 IP：换地址重放无效（同一 NAT 出口仍可用）。
	if payload.IP != contextx.IP(ctx) {
		return regionChallengePayload{}, regionChallengeInvalid("登录地址已变化，请重新登录")
	}
	if s.regionChallengeUsed(payload.ID, now) {
		return regionChallengePayload{}, regionChallengeInvalid("验证信息已使用，请重新登录")
	}
	return payload, nil
}

// regionChallengeUsed 报告挑战是否已经成功使用过。顺手清理过期的记录，
// 防止 used 集合无限增长。
func (s *Service) regionChallengeUsed(id string, now time.Time) bool {
	s.regionUsedMu.Lock()
	defer s.regionUsedMu.Unlock()
	for key, expiresAt := range s.regionUsed {
		if !expiresAt.After(now) {
			delete(s.regionUsed, key)
		}
	}
	_, used := s.regionUsed[id]
	return used
}

// markRegionChallengeUsed 在验证成功的那个请求里把挑战标记为已用。
func (s *Service) markRegionChallengeUsed(id string, expiresAt int64) {
	s.regionUsedMu.Lock()
	defer s.regionUsedMu.Unlock()
	s.regionUsed[id] = time.Unix(expiresAt, 0)
}

// regionChallengeInvalid 是挑战/验证码相关的参数错误。
func regionChallengeInvalid(message string) *services.Error {
	return services.NewError(400, model.CodeValidationFailed, message)
}
