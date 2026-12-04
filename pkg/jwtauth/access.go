package jwtauth

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// allowedMethods 是算法白名单：HS256 写死。解析时拒绝任何其他 alg 头，
// 防止 alg 混淆攻击（RS256 公钥当 HS256 密钥、none 等）。
var allowedMethods = []string{jwt.SigningMethodHS256.Alg()}

// AccessClaims 是 Access Token 的载荷：属主与所属登录会话。
// 校验通过后仍需查库确认会话未吊销、用户有效（system-design 3.7）。
type AccessClaims struct {
	UserID    string `json:"uid"`
	SessionID string `json:"sid"`
	jwt.RegisteredClaims
}

// IssueAccess 用 HS256 签发 Access Token。now 由调用方从 pkg/clock 取，
// ttl 是有效期。密钥为空直接拒绝。
func IssueAccess(secret []byte, userID, sessionID string, now time.Time, ttl time.Duration) (string, error) {
	if len(secret) == 0 {
		return "", errors.New("签发 Access Token 需要非空的签名密钥")
	}
	claims := AccessClaims{
		UserID:    userID,
		SessionID: sessionID,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
			ID:        uuid.NewString(), // jti：唯一标识，便于审计
		},
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(secret)
	if err != nil {
		return "", fmt.Errorf("failed to sign access token: %w", err)
	}
	return signed, nil
}

// VerifyAccess 校验签名、算法白名单与过期时间。now 由调用方从 pkg/clock 取，
// 同一份 token 用假时钟可测过期。错误用 errors.Is(err, jwt.ErrTokenExpired) 区分过期。
// 通过只代表 token 本身有效；会话吊销与用户状态由调用方继续查库。
func VerifyAccess(secret []byte, tokenString string, now time.Time) (*AccessClaims, error) {
	if len(secret) == 0 {
		return nil, errors.New("校验 Access Token 需要非空的签名密钥")
	}
	var claims AccessClaims
	_, err := jwt.ParseWithClaims(tokenString, &claims, func(*jwt.Token) (any, error) { return secret, nil },
		jwt.WithValidMethods(allowedMethods),              // 算法写死，不加就可能被 alg 混淆攻击
		jwt.WithExpirationRequired(),                      // 没有 exp 的 token 直接拒绝
		jwt.WithTimeFunc(func() time.Time { return now }), // 校验时钟与签发时钟同源
	)
	if err != nil {
		return nil, fmt.Errorf("failed to verify access token: %w", err)
	}
	return &claims, nil
}
