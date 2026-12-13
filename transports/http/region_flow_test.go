// 异地登录地区守卫（票 25）的黑盒用例：真实路由、真实装配、临时库、
// 假时钟、内存地区解析器与记录型邮件渠道。客户端 IP 经可信代理头注入：
// testkit 的请求从 127.0.0.1 发出，把 127.0.0.1 列为可信代理后
// X-Forwarded-For 才会被当作真实客户端地址。
package http_test

import (
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/config"
	"git.podcode.net/podcode/hermes/pkg/geoip"
	"git.podcode.net/podcode/hermes/pkg/mail"
)

const (
	regionIPOtherCity = "203.0.113.10" // 深圳（广东）
	regionIPNewCity   = "203.0.113.20" // 北京
	regionIPUnknown   = "203.0.113.30" // 库里查不到
)

func regionConfig(t *testing.T, stepUp bool) *config.Config {
	t.Helper()
	cfg := testkit.NewTestConfig(t)
	cfg.Auth.RegionGuard.Enabled = true
	// 把测试客户端自身（127.0.0.1）列为可信代理，X-Forwarded-For 才会被
	// 当作客户端地址；否则内网地址一律放行，测不到地区校验。
	cfg.Server.TrustedProxies = []string{"127.0.0.1"}
	cfg.Auth.StepUp.Enabled = stepUp
	return cfg
}

func regionResolver() geoip.Resolver {
	return geoip.NewMapResolver(map[string]string{
		regionIPOtherCity: "中国|广东省|深圳市|电信|CN",
		regionIPNewCity:   "中国|北京市|北京市|联通|CN",
		regionIPUnknown:   "0|0|0|0|0",
	}, geoip.GranularityCity)
}

func newRegionKit(t *testing.T, stepUp bool) *testkit.Kit {
	t.Helper()
	// 管理 CLI 的测试缝会用同一份配置另建一次装配（没有注入地区库），
	// 会打一条合法的降级 WARN；用例输出保持安静。
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	return testkit.New(t, testkit.Options{Cfg: regionConfig(t, stepUp), GeoIP: regionResolver(), Log: log})
}

// regionLogin 从指定客户端地址登录；不动 k.Token。
func regionLogin(t *testing.T, k *testkit.Kit, email, password, ip string) (int, testkit.Envelope) {
	t.Helper()
	return k.PostJSONAs("/api/v1/auth/login",
		map[string]string{"email": email, "password": password},
		map[string]string{"X-Forwarded-For": ip, "User-Agent": "UA/" + ip})
}

func verifyRegionFrom(t *testing.T, k *testkit.Kit, ip, token, code string) (int, testkit.Envelope) {
	t.Helper()
	return k.PostJSONAs("/api/v1/auth/verify-region",
		map[string]string{"challenge_token": token, "code": code},
		map[string]string{"X-Forwarded-For": ip})
}

func resendRegionFrom(t *testing.T, k *testkit.Kit, ip, token string) (int, testkit.Envelope) {
	t.Helper()
	return k.PostJSONAs("/api/v1/auth/resend-region-code",
		map[string]string{"challenge_token": token},
		map[string]string{"X-Forwarded-For": ip})
}

// regionChallengeMeta 解出 403 回应里的挑战信息。
func regionChallengeMeta(t *testing.T, env testkit.Envelope) (token, from, to string, cooldown, expires float64) {
	t.Helper()
	require.NotNil(t, env.Meta)
	var ok bool
	token, ok = env.Meta["challenge_token"].(string)
	require.True(t, ok, "meta.challenge_token 必须是字符串: %+v", env.Meta)
	from, _ = env.Meta["from_region"].(string)
	to, _ = env.Meta["to_region"].(string)
	cooldown, _ = env.Meta["cooldown_seconds"].(float64)
	expires, _ = env.Meta["expires_in"].(float64)
	return token, from, to, cooldown, expires
}

func loadUser(t *testing.T, k *testkit.Kit, userID string) model.User {
	t.Helper()
	var user model.User
	require.NoError(t, k.DB.Where("id = ?", userID).First(&user).Error)
	return user
}

func sessionsOf(t *testing.T, k *testkit.Kit, userID string) []model.LoginSession {
	t.Helper()
	var rows []model.LoginSession
	require.NoError(t, k.DB.Where("user_id = ?", userID).Order("created_at ASC").Find(&rows).Error)
	return rows
}

// TestRegionFlow_FirstLoginThenCrossCityVerification 覆盖主线：首次公网
// 登录记录城市级可信地区；同城放行；内网放行且不覆盖；异地登录发码并
// 返回 403；正确验证码后替换地区、吊销其他登录、发通知并签发令牌。
func TestRegionFlow_FirstLoginThenCrossCityVerification(t *testing.T) {
	k := newRegionKit(t, false)
	const email = "region-main@example.com"
	k.NewUser(email, "password-123")
	userID := k.OwnerIDByEmail(email)

	// 首次公网登录：记录初始地区并放行。
	status, env := regionLogin(t, k, email, "password-123", regionIPOtherCity)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	user := loadUser(t, k, userID)
	assert.Equal(t, "中国|广东省|深圳市", user.TrustedRegion)
	assert.Equal(t, "中国·广东·深圳", user.TrustedRegionLabel)

	// 同城再次登录直接放行。
	status, env = regionLogin(t, k, email, "password-123", regionIPOtherCity)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)

	// 内网/回环登录放行且不覆盖可信地区。
	status, env = k.Login(email, "password-123")
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	assert.Equal(t, "中国|广东省|深圳市", loadUser(t, k, userID).TrustedRegion)

	// 跨城市登录：不发令牌，返回 403 并发 6 位验证码。
	k.Mail.Reset()
	status, env = regionLogin(t, k, email, "password-123", regionIPNewCity)
	require.Equal(t, http.StatusForbidden, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeRegionVerificationRequired, env.Error.Code)
	assert.Equal(t, "null", string(env.Data), "异地登录绝不返回令牌")
	challenge, from, to, cooldown, expires := regionChallengeMeta(t, env)
	assert.Equal(t, "中国·广东·深圳", from)
	assert.Equal(t, "中国·北京·北京", to)
	assert.Positive(t, cooldown)
	assert.EqualValues(t, 600, expires)
	code := k.Mail.LastCode()
	require.Len(t, code, 6)
	assert.Equal(t, mail.SubjectLoginRegionCode, k.Mail.Sent()[0].Subject)

	// 正确验证码：签发令牌、替换地区、其他登录全部下线、发通知邮件。
	status, env = verifyRegionFrom(t, k, regionIPNewCity, challenge, code)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	access, refresh := testkit.TokenPair(t, env)
	require.NotEmpty(t, access)
	require.NotEmpty(t, refresh)
	assert.Equal(t, "中国|北京市|北京市", loadUser(t, k, userID).TrustedRegion)
	assert.Equal(t, "中国·北京·北京", loadUser(t, k, userID).TrustedRegionLabel)

	var active, revoked int
	for _, row := range sessionsOf(t, k, userID) {
		if row.RevokedAt == nil {
			active++
			continue
		}
		if row.RevokeReason == model.SessionRevokeRegionChanged {
			revoked++
		}
	}
	assert.Equal(t, 1, active, "验证后只剩新登录有效")
	assert.GreaterOrEqual(t, revoked, 2, "旧城市与内网登录都应被吊销")
	sent := k.Mail.Sent()
	require.NotEmpty(t, sent)
	assert.Equal(t, mail.SubjectLoginRegionChanged, sent[len(sent)-1].Subject)

	// 新城市此后直接放行；回到旧城市再次触发验证。
	status, env = regionLogin(t, k, email, "password-123", regionIPNewCity)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	status, env = regionLogin(t, k, email, "password-123", regionIPOtherCity)
	require.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, model.CodeRegionVerificationRequired, env.Error.Code)
}

// TestRegionFlow_LockoutAfterRepeatedWrongCodes 覆盖连续错码锁定：5 次错码
// 后 429 region_locked（带 retry_after）并发展警邮件；锁定期登录 429；
// 到期后自动恢复（重新走异地验证而不是一直锁死）。
func TestRegionFlow_LockoutAfterRepeatedWrongCodes(t *testing.T) {
	k := newRegionKit(t, false)
	const email = "region-lock@example.com"
	k.NewUser(email, "password-123")
	userID := k.OwnerIDByEmail(email)

	status, env := regionLogin(t, k, email, "password-123", regionIPOtherCity)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)

	k.Mail.Reset()
	status, env = regionLogin(t, k, email, "password-123", regionIPNewCity)
	require.Equal(t, http.StatusForbidden, status)
	challenge, _, _, _, _ := regionChallengeMeta(t, env)
	code := k.Mail.LastCode()
	bad := "000000"
	if code == bad {
		bad = "000001"
	}
	for i := range 5 {
		status, env = verifyRegionFrom(t, k, regionIPNewCity, challenge, bad)
		if i < 4 {
			require.Equal(t, http.StatusBadRequest, status, "第 %d 次错码: %+v", i+1, env.Error)
			continue
		}
		require.Equal(t, http.StatusTooManyRequests, status)
		require.NotNil(t, env.Error)
		assert.Equal(t, model.CodeRegionLocked, env.Error.Code)
		retry, ok := env.Meta["retry_after"].(float64)
		require.True(t, ok, "429 必须带 meta.retry_after")
		assert.Positive(t, retry)
	}
	sent := k.Mail.Sent()
	require.NotEmpty(t, sent)
	assert.Equal(t, mail.SubjectLoginRegionLocked, sent[len(sent)-1].Subject)
	locked := loadUser(t, k, userID)
	require.NotNil(t, locked.RegionLockedUntil)
	assert.GreaterOrEqual(t, locked.RegionFailCount, 5)

	// 锁定期间即使口令正确也返回 429 region_locked。
	status, env = regionLogin(t, k, email, "password-123", regionIPNewCity)
	require.Equal(t, http.StatusTooManyRequests, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeRegionLocked, env.Error.Code)
	retry, ok := env.Meta["retry_after"].(float64)
	require.True(t, ok)
	assert.Positive(t, retry)

	// 锁定到期：自动恢复，重新走异地验证（403），不再 429。
	k.Clock.Advance(31 * time.Minute)
	status, env = regionLogin(t, k, email, "password-123", regionIPNewCity)
	require.Equal(t, http.StatusForbidden, status, "%+v", env.Error)
	assert.Equal(t, model.CodeRegionVerificationRequired, env.Error.Code)
}

// TestRegionFlow_WrongPasswordNeverLeaksRegion 覆盖先后顺序：口令错误时
// 不触发地区检查、不发验证码，回应与普通错码一致。
func TestRegionFlow_WrongPasswordNeverLeaksRegion(t *testing.T) {
	k := newRegionKit(t, false)
	const email = "region-order@example.com"
	k.NewUser(email, "password-123")
	status, env := regionLogin(t, k, email, "password-123", regionIPOtherCity)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)

	k.Mail.Reset()
	status, env = regionLogin(t, k, email, "wrong-password", regionIPNewCity)
	require.Equal(t, http.StatusUnauthorized, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeInvalidCredentials, env.Error.Code)
	assert.Empty(t, k.Mail.Sent(), "口令错误绝不能触发异地登录验证码邮件")
}

// TestRegionFlow_UnknownLocationNeverBecomesTrusted 覆盖查不到归属地：
// 按 unknown 触发验证，但验证通过后绝不把 unknown 写成可信地区。
func TestRegionFlow_UnknownLocationNeverBecomesTrusted(t *testing.T) {
	k := newRegionKit(t, false)
	const email = "region-unknown@example.com"
	k.NewUser(email, "password-123")
	userID := k.OwnerIDByEmail(email)

	status, env := regionLogin(t, k, email, "password-123", regionIPUnknown)
	require.Equal(t, http.StatusForbidden, status, "%+v", env.Error)
	challenge, _, to, _, _ := regionChallengeMeta(t, env)
	assert.Equal(t, geoip.UnknownLabel, to)
	code := k.Mail.LastCode()
	require.Len(t, code, 6)

	status, env = verifyRegionFrom(t, k, regionIPUnknown, challenge, code)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	assert.Empty(t, loadUser(t, k, userID).TrustedRegion, "unknown 绝不写成可信地区")

	// 首次已知地区登录：记录初始地区并放行。
	status, env = regionLogin(t, k, email, "password-123", regionIPOtherCity)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	assert.Equal(t, "中国|广东省|深圳市", loadUser(t, k, userID).TrustedRegion)
}

// TestRegionFlow_VerifyGrantsStepUpUnlock 覆盖与票 26 的衔接：异地验证
// 通过后邮箱刚验证过，新登录会话直接获得高危操作解锁态，不再重复要码。
func TestRegionFlow_VerifyGrantsStepUpUnlock(t *testing.T) {
	k := newRegionKit(t, true)
	const email = "region-stepup@example.com"
	k.NewUser(email, "password-123")
	userID := k.OwnerIDByEmail(email)

	status, env := regionLogin(t, k, email, "password-123", regionIPOtherCity)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	k.Mail.Reset()
	status, env = regionLogin(t, k, email, "password-123", regionIPNewCity)
	require.Equal(t, http.StatusForbidden, status)
	challenge, _, _, _, _ := regionChallengeMeta(t, env)
	code := k.Mail.LastCode()

	status, env = verifyRegionFrom(t, k, regionIPNewCity, challenge, code)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	access, _ := testkit.TokenPair(t, env)

	var active model.LoginSession
	require.NoError(t, k.DB.Where("user_id = ? AND revoked_at IS NULL", userID).First(&active).Error)
	require.NotNil(t, active.StepUpVerifiedUntil, "新登录应同时获得高危操作解锁态")

	// 行为断言：高危端点（创建接入码）直接放行。
	status, env = k.PostJSONWithToken("/api/v1/tokens", map[string]string{"name": "after-region"}, access)
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)
}

// TestRegionFlow_ResendCooldown 覆盖重发：60 秒冷却内 429 rate_limited，
// 冷却后重发成功并发出新验证码。
func TestRegionFlow_ResendCooldown(t *testing.T) {
	k := newRegionKit(t, false)
	const email = "region-resend@example.com"
	k.NewUser(email, "password-123")
	status, env := regionLogin(t, k, email, "password-123", regionIPOtherCity)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)

	k.Mail.Reset()
	status, env = regionLogin(t, k, email, "password-123", regionIPNewCity)
	require.Equal(t, http.StatusForbidden, status)
	challenge, _, _, cooldown, _ := regionChallengeMeta(t, env)
	assert.Positive(t, cooldown)
	k.Mail.Reset()

	status, env = resendRegionFrom(t, k, regionIPNewCity, challenge)
	require.Equal(t, http.StatusTooManyRequests, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, model.CodeRateLimited, env.Error.Code)

	k.Clock.Advance(61 * time.Second)
	status, env = resendRegionFrom(t, k, regionIPNewCity, challenge)
	require.Equal(t, http.StatusAccepted, status, "%+v", env.Error)
	sent := k.Mail.Sent()
	require.NotEmpty(t, sent)
	assert.Equal(t, mail.SubjectLoginRegionCode, sent[len(sent)-1].Subject)
}
