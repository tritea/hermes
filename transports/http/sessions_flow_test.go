// \u767b\u5f55\u4f1a\u8bdd\u4e0e\u5bc6\u7801\u63a5\u53e3\u7684\u9ed1\u76d2\u7528\u4f8b\uff1a\u7ecf testkit \u4ece\u771f\u5b9e\u88c5\u914d\u4e00\u8def\u6253\u5230\u54cd\u5e94\u5305\u7edc\u3002
package http_test

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
)

// loginDevice \u7528\u7ed9\u5b9a\u6d4f\u89c8\u5668\u6807\u8bc6\u767b\u5f55\u4e00\u53f0\u8bbe\u5907\uff0c\u8fd4\u56de\u4ee4\u724c\u5bf9\u3002
func loginDevice(t *testing.T, k *testkit.Kit, ua string) (string, string) {
	t.Helper()
	status, env := k.LoginWithUA("root@example.com", "pw-12345678", ua)
	require.Equal(t, http.StatusOK, status, "\u767b\u5f55\u5e94\u6210\u529f")
	return testkit.TokenPair(t, env)
}

func TestSessionsFlow_RefreshRotateReplay(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")
	access, refresh := loginDevice(t, k, "desktop/1")

	// access token 可用：/auth/me 返回当前用户视图。
	status, env := k.DoJSON(http.MethodGet, "/api/v1/auth/me", access, nil)
	require.Equal(t, http.StatusOK, status)
	var me struct {
		User struct {
			ID       string         `json:"id"`
			Email    string         `json:"email"`
			Role     string         `json:"role"`
			Status   string         `json:"status"`
			Settings map[string]any `json:"settings"`
		} `json:"user"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &me))
	assert.Equal(t, "root@example.com", me.User.Email)
	assert.Equal(t, "admin", me.User.Role)
	assert.NotEmpty(t, me.User.Settings, "user 视图带设置")

	// 续期：新令牌对可用，旧 access token 还没过期但已随族轮换……先看新 token。
	status, env = k.DoJSON(http.MethodPost, "/api/v1/auth/refresh", "", map[string]string{"refresh_token": refresh})
	require.Equal(t, http.StatusOK, status)
	access2, refresh2 := testkit.TokenPair(t, env)
	status, _ = k.DoJSON(http.MethodGet, "/api/v1/auth/me", access2, nil)
	require.Equal(t, http.StatusOK, status)

	// 重放旧 refresh token：401，整个登录族下线。
	status, env = k.DoJSON(http.MethodPost, "/api/v1/auth/refresh", "", map[string]string{"refresh_token": refresh})
	require.Equal(t, http.StatusUnauthorized, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "unauthorized", env.Error.Code)

	// 族里那条也死了：新 access token 立即失效，新 refresh token 也续不动。
	status, _ = k.DoJSON(http.MethodGet, "/api/v1/auth/me", access2, nil)
	require.Equal(t, http.StatusUnauthorized, status)
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/auth/refresh", "", map[string]string{"refresh_token": refresh2})
	require.Equal(t, http.StatusUnauthorized, status)
}

func TestSessionsFlow_ListAndRevoke(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")
	phoneAccess, _ := loginDevice(t, k, "phone/1")
	desktopAccess, desktopRefresh := loginDevice(t, k, "desktop/1")

	// 列表：两条登录，is_current 标出调用方；字段形态与 api.md 一致。
	status, env := k.DoJSON(http.MethodGet, "/api/v1/auth/sessions", desktopAccess, nil)
	require.Equal(t, http.StatusOK, status)
	var items []struct {
		ID         string `json:"id"`
		UserAgent  string `json:"user_agent"`
		IP         string `json:"ip"`
		CreatedAt  string `json:"created_at"`
		LastSeenAt string `json:"last_seen_at"`
		IsCurrent  bool   `json:"is_current"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &items))
	require.Len(t, items, 2)
	byUA := func(ua string) (string, bool) {
		for _, it := range items {
			if it.UserAgent == ua {
				return it.ID, it.IsCurrent
			}
		}
		return "", false
	}
	phoneID, phoneCurrent := byUA("phone/1")
	desktopID, desktopCurrent := byUA("desktop/1")
	require.NotEmpty(t, phoneID)
	require.NotEmpty(t, desktopID)
	assert.False(t, phoneCurrent, "desktop 的视角里 phone 不是当前登录")
	assert.True(t, desktopCurrent)
	assert.NotEmpty(t, desktopRefresh)

	// desktop 下线 phone：phone 的 access token 立即失效。
	status, _ = k.DoJSON(http.MethodDelete, "/api/v1/auth/sessions/"+phoneID, desktopAccess, nil)
	require.Equal(t, http.StatusNoContent, status, "下线返回 204 无正文")
	status, _ = k.DoJSON(http.MethodGet, "/api/v1/auth/me", phoneAccess, nil)
	require.Equal(t, http.StatusUnauthorized, status)

	// 列表里只剩一条。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/auth/sessions", desktopAccess, nil)
	require.Equal(t, http.StatusOK, status)
	require.NoError(t, json.Unmarshal(env.Data, &items))
	require.Len(t, items, 1)

	// 下线当前登录：409；下线不存在的 id：404。
	status, env = k.DoJSON(http.MethodDelete, "/api/v1/auth/sessions/"+desktopID, desktopAccess, nil)
	require.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "conflict", env.Error.Code)
	status, env = k.DoJSON(http.MethodDelete, "/api/v1/auth/sessions/00000000-0000-0000-0000-000000000000", desktopAccess, nil)
	require.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "not_found", env.Error.Code)
}

func TestSessionsFlow_ChangePassword(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")
	phoneAccess, _ := loginDevice(t, k, "phone/1")
	desktopAccess, desktopRefresh := loginDevice(t, k, "desktop/1")

	// 手机改密码：电脑全部下线，手机保留。
	status, env := k.DoJSON(http.MethodPost, "/api/v1/auth/change-password", phoneAccess,
		map[string]string{"current_password": "pw-12345678", "new_password": "new-password-9"})
	require.Equal(t, http.StatusNoContent, status, "改密码返回 204")
	require.Empty(t, env.Data, "204 无正文")

	// 电脑：access token 失效，refresh token 也续不动。
	status, _ = k.DoJSON(http.MethodGet, "/api/v1/auth/me", desktopAccess, nil)
	require.Equal(t, http.StatusUnauthorized, status)
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/auth/refresh", "", map[string]string{"refresh_token": desktopRefresh})
	require.Equal(t, http.StatusUnauthorized, status)

	// 手机仍然有效。
	status, _ = k.DoJSON(http.MethodGet, "/api/v1/auth/me", phoneAccess, nil)
	require.Equal(t, http.StatusOK, status)

	// 错的当前密码：400 validation_failed，字段是 current_password。
	status, env = k.DoJSON(http.MethodPost, "/api/v1/auth/change-password", phoneAccess,
		map[string]string{"current_password": "totally-wrong", "new_password": "new-password-8"})
	require.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "validation_failed", env.Error.Code)

	// 新密码登录成功。
	status, _ = k.Login("root@example.com", "new-password-9")
	require.Equal(t, http.StatusOK, status)
}

func TestSessionsFlow_ForgotAndReset(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")
	phoneAccess, _ := loginDevice(t, k, "phone/1")
	desktopAccess, _ := loginDevice(t, k, "desktop/1")

	// 找回：恒定 202；重置链接在假渠道截获的邮件里。
	status, _ := k.ForgotPassword("root@example.com")
	require.Equal(t, http.StatusAccepted, status)
	sent, ok := k.Mail.Last()
	require.True(t, ok)
	marker := "#token="
	i := strings.Index(sent.Body, marker)
	require.GreaterOrEqual(t, i, 0, "邮件必须带重置链接")
	token := sent.Body[i+len(marker):]
	if j := strings.IndexAny(token, " \t\r\n"); j >= 0 {
		token = token[:j]
	}

	// 重置：204，全部登录下线。
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/auth/reset-password", "",
		map[string]string{"token": token, "new_password": "brand-new-pw-1"})
	require.Equal(t, http.StatusNoContent, status)

	status, _ = k.DoJSON(http.MethodGet, "/api/v1/auth/me", phoneAccess, nil)
	require.Equal(t, http.StatusUnauthorized, status)
	status, _ = k.DoJSON(http.MethodGet, "/api/v1/auth/me", desktopAccess, nil)
	require.Equal(t, http.StatusUnauthorized, status)

	// 新口令能登录；同一令牌再用一次：400。
	status, _ = k.Login("root@example.com", "brand-new-pw-1")
	require.Equal(t, http.StatusOK, status)
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/auth/reset-password", "",
		map[string]string{"token": token, "new_password": "another-pw-123"})
	require.Equal(t, http.StatusBadRequest, status)
}

func TestSessionsFlow_LogoutRevokesOne(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")
	phoneAccess, phoneRefresh := loginDevice(t, k, "phone/1")
	desktopAccess, _ := loginDevice(t, k, "desktop/1")

	// 退出手机：204；手机的 access token 失效，电脑不受影响。
	status, _ := k.DoJSON(http.MethodPost, "/api/v1/auth/logout", "",
		map[string]string{"refresh_token": phoneRefresh})
	require.Equal(t, http.StatusNoContent, status)
	status, _ = k.DoJSON(http.MethodGet, "/api/v1/auth/me", phoneAccess, nil)
	require.Equal(t, http.StatusUnauthorized, status)
	status, _ = k.DoJSON(http.MethodGet, "/api/v1/auth/me", desktopAccess, nil)
	require.Equal(t, http.StatusOK, status)

	// 幂等：同一个 token 再退出一次还是 204；乱造的 token 也是 204。
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/auth/logout", "", map[string]string{"refresh_token": phoneRefresh})
	require.Equal(t, http.StatusNoContent, status)
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/auth/logout", "", map[string]string{"refresh_token": "made-up"})
	require.Equal(t, http.StatusNoContent, status)
}

func TestSessionsFlow_RequireAuthSemantics(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	// 没带凭证：401 unauthorized。
	status, env := k.DoJSON(http.MethodGet, "/api/v1/auth/me", "", nil)
	require.Equal(t, http.StatusUnauthorized, status)
	require.NotNil(t, env.Error)
	assert.Equal(t, "unauthorized", env.Error.Code)

	// 乱造的凭证：401。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/auth/me", "not-a-jwt", nil)
	require.Equal(t, http.StatusUnauthorized, status)
	assert.Equal(t, "unauthorized", env.Error.Code)

	// API Token 访问非 hook 接口：403 forbidden（api.md 第 3 节）。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/auth/me", "hermes_abc_DEF123", nil)
	require.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "forbidden", env.Error.Code)
}

func TestSessionsFlow_NewDeviceEmailBlackBox(t *testing.T) {
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")

	// 第一台设备登录：发新设备提醒。
	status, _ := k.LoginWithUA("root@example.com", "pw-12345678", "Mozilla/5.0 desktop")
	require.Equal(t, http.StatusOK, status)
	require.Len(t, k.Mail.Sent(), 1, "新设备登录发一封提醒邮件")

	// 同设备再登录：不发。
	status, _ = k.LoginWithUA("root@example.com", "pw-12345678", "Mozilla/5.0 desktop")
	require.Equal(t, http.StatusOK, status)
	assert.Len(t, k.Mail.Sent(), 1)

	// 换浏览器标识：再发一封。
	status, _ = k.LoginWithUA("root@example.com", "pw-12345678", "Mozilla/5.0 phone")
	require.Equal(t, http.StatusOK, status)
	assert.Len(t, k.Mail.Sent(), 2)
}

func TestSessionsFlow_OnPostgres(t *testing.T) {
	if os.Getenv("HERMES_TEST_PG_DSN") == "" {
		t.Skip("HERMES_TEST_PG_DSN 未设置：跳过 PostgreSQL 黑盒用例")
	}
	k := testkit.New(t)
	k.AddAdminUser("root@example.com", "pw-12345678", "admin")
	access, refresh := loginDevice(t, k, "desktop/1")
	status, _ := k.DoJSON(http.MethodPost, "/api/v1/auth/refresh", "", map[string]string{"refresh_token": refresh})
	require.Equal(t, http.StatusOK, status)
	status, _ = k.DoJSON(http.MethodGet, "/api/v1/auth/me", access, nil)
	require.Equal(t, http.StatusOK, status)
}
