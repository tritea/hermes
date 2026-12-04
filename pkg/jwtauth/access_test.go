package jwtauth_test

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/pkg/jwtauth"
)

var (
	secret = []byte("testkit-jwt-secret-0123456789abcdef0123456789abcdef")
	now    = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ttl    = 2 * time.Hour
)

func TestIssueAndVerify_RoundTrip(t *testing.T) {
	signed, err := jwtauth.IssueAccess(secret, "u-1", "s-1", now, ttl)
	require.NoError(t, err)
	require.NotEmpty(t, signed)

	claims, err := jwtauth.VerifyAccess(secret, signed, now.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, "u-1", claims.UserID)
	assert.Equal(t, "s-1", claims.SessionID)
	assert.Equal(t, "u-1", claims.Subject)
	require.NotNil(t, claims.ExpiresAt)
	assert.True(t, claims.ExpiresAt.Time.Equal(now.Add(ttl)), "exp 应为 now+ttl")
	require.NotNil(t, claims.IssuedAt)
	assert.True(t, claims.IssuedAt.Time.Equal(now), "iat 应为签发时刻")
	assert.NotEmpty(t, claims.ID, "jti 应当存在，便于审计追溯")
}

func TestVerifyAccess_RejectsBadTokens(t *testing.T) {
	good, err := jwtauth.IssueAccess(secret, "u-1", "s-1", now, ttl)
	require.NoError(t, err)

	// 用别的密钥签一份、用 HS512 签一份、造一份 alg=none 的。
	otherKey := []byte("another-secret-0123456789abcdef0123456789ab")
	wrongSign, err := jwtauth.IssueAccess(otherKey, "u-1", "s-1", now, ttl)
	require.NoError(t, err)

	hs512 := jwt.NewWithClaims(jwt.SigningMethodHS512, jwtauth.AccessClaims{
		UserID: "u-1", SessionID: "s-1",
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "u-1",
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		},
	})
	hs512Signed, err := hs512.SignedString(secret)
	require.NoError(t, err)

	none := jwt.NewWithClaims(jwt.SigningMethodNone, jwtauth.AccessClaims{
		UserID: "u-1", SessionID: "s-1",
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "u-1",
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		},
	})
	noneSigned, err := none.SignedString(jwt.UnsafeAllowNoneSignatureType)
	require.NoError(t, err)

	// 缺 exp 的 token：payload 部分手工构造。
	unsignedNoExp := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"uid": "u-1"})
	noExpSigned, err := unsignedNoExp.SignedString(secret)
	require.NoError(t, err)

	// 篡改 payload：good 的头 + wrongSign 的载荷 + good 的签名，签名必不匹配。
	parts := strings.Split(good, ".")
	otherParts := strings.Split(wrongSign, ".")
	tampered := parts[0] + "." + otherParts[1] + "." + parts[2]

	cases := []struct {
		name  string
		token string
	}{
		{"wrong_signing_secret", wrongSign},
		{"alg_hs512", hs512Signed},
		{"alg_none", noneSigned},
		{"missing_exp", noExpSigned},
		{"tampered_payload", tampered},
		{"garbage", "not-a-jwt"},
		{"empty", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := jwtauth.VerifyAccess(secret, tc.token, now)
			require.Error(t, err, "算法写死为 HS256；任何其他 alg、坏签名、缺 exp 都必须拒绝")
		})
	}
}

func TestVerifyAccess_EnforcesExpiry(t *testing.T) {
	signed, err := jwtauth.IssueAccess(secret, "u-1", "s-1", now, ttl)
	require.NoError(t, err)

	// 有效期内通过；过期后同一份 token 拒绝，错误可识别为过期。
	_, err = jwtauth.VerifyAccess(secret, signed, now.Add(ttl-time.Second))
	require.NoError(t, err, "有效期内仍应通过")

	_, err = jwtauth.VerifyAccess(secret, signed, now.Add(ttl))
	require.Error(t, err)
	assert.ErrorIs(t, err, jwt.ErrTokenExpired, "调用方应能区分过期与其它错误")

	// nbf 在未来（时钟偏差保护）：校验时刻早于 nbf 必须拒绝。
	future := jwt.NewWithClaims(jwt.SigningMethodHS256, jwtauth.AccessClaims{
		UserID: "u-1", SessionID: "s-1",
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "u-1",
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
			NotBefore: jwt.NewNumericDate(now.Add(time.Hour)),
		},
	})
	futureSigned, err := future.SignedString(secret)
	require.NoError(t, err)
	_, err = jwtauth.VerifyAccess(secret, futureSigned, now)
	require.Error(t, err, "nbf 在校验时刻之后的 token 应当拒绝")
}

func TestAccess_EmptySecret_Fails(t *testing.T) {
	_, err := jwtauth.IssueAccess(nil, "u-1", "s-1", now, ttl)
	require.Error(t, err)
	_, err = jwtauth.VerifyAccess(nil, "x", now)
	require.Error(t, err)
}
