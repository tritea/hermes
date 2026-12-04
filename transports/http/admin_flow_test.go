// 管理员接口的黑盒用例（票 14 验收，api.md 第 11 节）：authz 矩阵、
// 停用级联全链路（挂起的调用回空回应、Token 立即失效）、审计只有元数据、
// 额度与注册开关的校验、重置邮件只发给用户本人。
package http_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/mail"
)

// adminUser 建一个管理员并登录，返回它的 Access Token。
func adminUser(t *testing.T, k *testkit.Kit, email string) string {
	t.Helper()
	return k.NewUser(email, "password-123")
}

// plainUser 走注册 + 验证码建一个 role=user 的普通用户，返回 Access Token
// （testkit.NewUser 经命令行建的都是 admin——管理员同时也是普通用户，
// 普通角色只能从注册路径来）。
func plainUser(t *testing.T, k *testkit.Kit, email string) string {
	t.Helper()
	st, env := k.Register(email, "password-123")
	require.Equal(t, http.StatusAccepted, st, "%+v", env.Error)
	code := k.Mail.LastCode()
	require.Len(t, code, 6)
	st, env = k.VerifyEmail(email, code)
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	return k.Token
}

// TestAdminFlow_AuthzMatrix 普通用户 403、未登录 401、管理员 200
// （api.md 第 11 节的准入规则，抽查全部只读端点）。
func TestAdminFlow_AuthzMatrix(t *testing.T) {
	k := testkit.New(t)
	adminToken := adminUser(t, k, "admin-authz@example.com")
	plainToken := plainUser(t, k, "plain-authz@example.com")

	paths := []string{
		"/api/v1/admin/users",
		"/api/v1/admin/audit",
		"/api/v1/admin/stats",
		"/api/v1/admin/settings",
	}
	for _, path := range paths {
		st, env := k.DoJSON("GET", path, plainToken, nil)
		require.Equal(t, http.StatusForbidden, st, path, "%+v", env.Error)
		assert.Equal(t, "forbidden", env.Error.Code, path)

		st, env = k.DoJSON("GET", path, "", nil)
		require.Equal(t, http.StatusUnauthorized, st, path)
		assert.Equal(t, "unauthorized", env.Error.Code, path)

		st, _ = k.DoJSON("GET", path, adminToken, nil)
		require.Equal(t, http.StatusOK, st, "%s 管理员必须可达: %+v", path, env.Error)
	}
}

// TestAdminFlow_DisableCascade 停用级联的全链路（票 14 验收第 2 条）：
// 挂起的调用立即回空回应、请求转 abandoned、登录与 API Token 立即失效。
func TestAdminFlow_DisableCascade(t *testing.T) {
	k := testkit.New(t)
	adminToken := adminUser(t, k, "admin-cascade@example.com")
	adminID := getUserIDByEmail(t, k, "admin-cascade@example.com")

	// 目标用户：建好、登录拿 Access Token、创建 API Token。
	k.NewUser("target-cascade@example.com", "password-123")
	targetID := getUserIDByEmail(t, k, "target-cascade@example.com")
	targetAccess := k.Token
	apiToken := k.CreateAPIToken("目标机器")

	// 目标发起一次会被挂起的 hook 上报。
	held := startHold(k, apiToken, bashHookBody("npm test"))
	reqID := waitPendingRequest(t, k, targetID)

	// 管理员停用目标用户。
	st, env := k.DoJSON("PATCH", "/api/v1/admin/users/"+targetID, adminToken,
		map[string]any{"status": "disabled"})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)

	// 挂起的调用立即回空回应（不带回决定）。
	body := readHeld(t, held)
	assert.Equal(t, "{}", string(body), "停用后挂起的调用回空回应")

	// 请求行转 abandoned，回应状态记 client_gone（等待被砍断）。
	var row model.Request
	require.NoError(t, k.DB.Where("id = ?", reqID).First(&row).Error)
	assert.Equal(t, model.RequestStatusAbandoned, row.Status)
	assert.Equal(t, model.ResponseStatusClientGone, row.ResponseStatus)

	// 登录记录全部下线；API Token 全部吊销。
	assert.Equal(t, int64(1), countRows(t, k, &model.LoginSession{},
		"user_id = ? AND revoke_reason = ?", targetID, model.SessionRevokeUserDisabled))
	var tok model.APIToken
	require.NoError(t, k.DB.Where("id in (SELECT id FROM api_tokens WHERE user_id = ?)", targetID).
		First(&tok).Error)
	require.NotNil(t, tok.RevokedAt, "API Token 必须被吊销")

	// 目标的 Access Token 下一次请求 401；API Token 下一次 hook 401。
	st, _ = k.DoJSON("GET", "/api/v1/requests", targetAccess, nil)
	assert.Equal(t, http.StatusUnauthorized, st, "停用用户的 Access Token 立即失效")
	hookRes := k.PostHook(apiToken, "user-prompt-submit", map[string]any{"session_id": "s1"})
	assert.Equal(t, http.StatusUnauthorized, hookRes.Status, "停用用户的 API Token 立即失效")

	// 审计：user.disabled，操作者记管理员。
	var audit model.AuditEntry
	require.NoError(t, k.DB.Where("action = ? AND target_id = ?", model.AuditUserDisabled, targetID).
		First(&audit).Error)
	assert.Equal(t, adminID, audit.UserID, "操作者记管理员")
}

// TestAdminFlow_DisableSelfRejected 管理员不能停用自己（409 conflict）。
func TestAdminFlow_DisableSelfRejected(t *testing.T) {
	k := testkit.New(t)
	adminToken := adminUser(t, k, "admin-self@example.com")
	adminID := getUserIDByEmail(t, k, "admin-self@example.com")

	st, env := k.DoJSON("PATCH", "/api/v1/admin/users/"+adminID, adminToken,
		map[string]any{"status": "disabled"})
	require.Equal(t, http.StatusConflict, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "conflict", env.Error.Code)
	assert.Contains(t, env.Error.Message, "不能停用自己")
}

// TestAdminFlow_DisableOtherAdmin 有两个管理员时可以停用其中一个。
// （“最后一个 active 管理员”的拒绝在 HTTP 上不可达：操作的管理员自己
// 必然是 active，计数总 ≥ 2；该守卫走命令行，services/admin 的服务级
// 用例与 cmd 的黑盒用例都在。）
func TestAdminFlow_DisableOtherAdmin(t *testing.T) {
	k := testkit.New(t)
	first := adminUser(t, k, "admin-last1@example.com")
	adminUser(t, k, "admin-last2@example.com")
	secondID := getUserIDByEmail(t, k, "admin-last2@example.com")

	st, env := k.DoJSON("PATCH", "/api/v1/admin/users/"+secondID, first,
		map[string]any{"status": "disabled"})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	var updated map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &updated))
	assert.Equal(t, "disabled", updated["status"], "更新后的用户视图带新状态")
	assert.Equal(t, "admin-last2@example.com", updated["email"])
}

// adminGet 管理员拉一个端点并断言 200，返回 data。
func adminGet(t *testing.T, k *testkit.Kit, adminToken, path string) map[string]any {
	t.Helper()
	st, env := k.DoJSON("GET", path, adminToken, nil)
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	var data map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &data))
	return data
}

// TestAdminFlow_AuditMetadataOnly 审计只有元数据：动作、目标、IP、时间，
// 不含 meta（票 14 验收第 5 条、ADR-0005）。
func TestAdminFlow_AuditMetadataOnly(t *testing.T) {
	k := testkit.New(t)
	adminToken := adminUser(t, k, "admin-audit@example.com")
	targetID := getUserIDByEmail(t, k, "admin-audit@example.com")

	// 造一条带 meta 的审计：调整额度写 admin.quota_changed。
	st, env := k.DoJSON("PATCH", "/api/v1/admin/users/"+targetID+"/quota", adminToken,
		map[string]any{"max_tokens": 5})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)

	// 原始 JSON 断言：items 里没有 meta 键。
	st, env = k.DoJSON("GET", "/api/v1/admin/audit", adminToken, nil)
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	raw := string(env.Data)
	assert.NotContains(t, raw, `"meta"`, "审计条目不允许出现 meta 键")

	data := adminGet(t, k, adminToken, "/api/v1/admin/audit")
	items, ok := data["items"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, items)
	first, ok := items[0].(map[string]any)
	require.True(t, ok)
	for _, key := range []string{"action", "target_type", "target_id", "ip", "created_at"} {
		require.Contains(t, first, key, "缺元数据列 %s", key)
	}
	assert.Equal(t, "admin.quota_changed", first["action"])
	assert.Equal(t, "user", first["target_type"])

	// action 过滤。
	data = adminGet(t, k, adminToken, "/api/v1/admin/audit?action=user.register")
	items, _ = data["items"].([]any)
	assert.Empty(t, items, "过滤后只剩该动作")
}

// TestAdminFlow_QuotaPatch 额度调整：落值、清空与范围校验。
func TestAdminFlow_QuotaPatch(t *testing.T) {
	k := testkit.New(t)
	adminToken := adminUser(t, k, "admin-quota@example.com")
	k.NewUser("target-quota@example.com", "password-123")
	targetID := getUserIDByEmail(t, k, "target-quota@example.com")

	st, env := k.DoJSON("PATCH", "/api/v1/admin/users/"+targetID+"/quota", adminToken,
		map[string]any{"max_tokens": 5, "max_holds": 10})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	updated := adminGet(t, k, adminToken, "/api/v1/admin/users?q=target-quota")
	items := updated["items"].([]any)
	require.Len(t, items, 1)
	row := items[0].(map[string]any)
	assert.Equal(t, float64(5), row["max_tokens"])
	assert.Equal(t, float64(10), row["max_holds"])

	// 显式 null：跟全局默认。
	st, env = k.DoJSON("PATCH", "/api/v1/admin/users/"+targetID+"/quota", adminToken,
		map[string]any{"max_tokens": nil})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	row = adminGet(t, k, adminToken, "/api/v1/admin/users?q=target-quota")["items"].([]any)[0].(map[string]any)
	assert.Nil(t, row["max_tokens"], "显式 null 清空覆盖")
	assert.Equal(t, float64(10), row["max_holds"], "未给出的键不动")

	// 超范围：400 validation_failed。
	st, env = k.DoJSON("PATCH", "/api/v1/admin/users/"+targetID+"/quota", adminToken,
		map[string]any{"max_tokens": 21})
	require.Equal(t, http.StatusBadRequest, st)
	require.NotNil(t, env.Error)
	assert.Equal(t, "validation_failed", env.Error.Code)

	// 空输入：400。
	st, _ = k.DoJSON("PATCH", "/api/v1/admin/users/"+targetID+"/quota", adminToken, map[string]any{})
	assert.Equal(t, http.StatusBadRequest, st)
}

// TestAdminFlow_Settings 注册开关：invite 不可设；closed 立即挡注册。
func TestAdminFlow_Settings(t *testing.T) {
	k := testkit.New(t)
	adminToken := adminUser(t, k, "admin-settings@example.com")

	// 测试配置播种 open：初始可注册。
	data := adminGet(t, k, adminToken, "/api/v1/admin/settings")
	assert.Equal(t, "open", data["registration_mode"])

	// invite 为以后的版本保留：400。
	st, env := k.DoJSON("PATCH", "/api/v1/admin/settings", adminToken,
		map[string]any{"registration_mode": "invite"})
	require.Equal(t, http.StatusBadRequest, st)
	assert.Equal(t, "validation_failed", env.Error.Code)

	// closed：立即生效——注册 403 registration_closed。
	st, env = k.DoJSON("PATCH", "/api/v1/admin/settings", adminToken,
		map[string]any{"registration_mode": "closed"})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	data = adminGet(t, k, adminToken, "/api/v1/admin/settings")
	assert.Equal(t, "closed", data["registration_mode"])

	st, env = k.Register("late@example.com", "pw-12345678")
	require.Equal(t, http.StatusForbidden, st)
	assert.Equal(t, "registration_closed", env.Error.Code)

	// 审计：admin.registration_mode_changed。
	var audit model.AuditEntry
	require.NoError(t, k.DB.Where("action = ?", model.AuditAdminRegistrationModeChanged).
		First(&audit).Error)
	assert.Equal(t, getUserIDByEmail(t, k, "admin-settings@example.com"), audit.UserID)
}

// TestAdminFlow_ResetEmail 重置邮件发给用户本人；管理员拿不到令牌。
func TestAdminFlow_ResetEmail(t *testing.T) {
	k := testkit.New(t)
	adminToken := adminUser(t, k, "admin-reset@example.com")
	k.NewUser("target-reset@example.com", "password-123")
	targetID := getUserIDByEmail(t, k, "target-reset@example.com")

	st, env := k.DoJSON("POST", "/api/v1/admin/users/"+targetID+"/reset-email", adminToken, nil)
	require.Equal(t, http.StatusAccepted, st, "%+v", env.Error)

	// 登录提醒也在假渠道里；只挑重置口令这一封。
	var resetMail *mail.Message
	for i := range k.Mail.Sent() {
		if strings.Contains(k.Mail.Sent()[i].Body, "/reset-password") {
			resetMail = &k.Mail.Sent()[i]
		}
	}
	require.NotNil(t, resetMail, "重置邮件必须发出")
	assert.Equal(t, "target-reset@example.com", resetMail.To, "邮件发给用户本人")

	var audit model.AuditEntry
	require.NoError(t, k.DB.Where("action = ?", model.AuditAdminResetEmailSent).First(&audit).Error)
	assert.Equal(t, getUserIDByEmail(t, k, "admin-reset@example.com"), audit.UserID)
	assert.Equal(t, targetID, audit.TargetID)
}

// TestAdminFlow_Stats 汇总统计：用户数、请求数、当前挂起数。
func TestAdminFlow_Stats(t *testing.T) {
	k := testkit.New(t)
	adminToken := adminUser(t, k, "admin-stats@example.com")
	apiToken := k.CreateAPIToken("统计机")
	uid := getUserIDByEmail(t, k, "admin-stats@example.com")

	// 挂一条 pending；随后用决策收尾。
	held := startHold(k, apiToken, bashHookBody("stats pending"))
	reqID := waitPendingRequest(t, k, uid)

	data := adminGet(t, k, adminToken, "/api/v1/admin/stats")
	assert.Equal(t, float64(1), data["users"])
	assert.Equal(t, float64(1), data["requests"])
	assert.Equal(t, float64(1), data["pending_holds"])

	st, env := k.PostJSON("/api/v1/requests/"+reqID+"/decision", map[string]any{"type": "deny"})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	readHeld(t, held)

	data = adminGet(t, k, adminToken, "/api/v1/admin/stats")
	assert.Equal(t, float64(1), data["requests"])
	assert.Equal(t, float64(0), data["pending_holds"], "决策后挂起数归零")
}

// TestAdminFlow_UserList 用户列表的搜索、过滤与字段形态。
func TestAdminFlow_UserList(t *testing.T) {
	k := testkit.New(t)
	adminToken := adminUser(t, k, "admin-list@example.com")
	plainUser(t, k, "seek@example.com")

	data := adminGet(t, k, adminToken, "/api/v1/admin/users?q=seek")
	items := data["items"].([]any)
	require.Len(t, items, 1)
	row := items[0].(map[string]any)
	assert.Equal(t, "seek@example.com", row["email"])
	assert.Equal(t, "user", row["role"], "注册路径的角色是 user")
	for _, key := range []string{"id", "status", "created_at", "last_login_at"} {
		require.Contains(t, row, key)
	}

	// status 过滤：停用后只有 disabled 的用户。
	st, env := k.DoJSON("PATCH", "/api/v1/admin/users/"+getUserIDByEmail(t, k, "seek@example.com"),
		adminToken, map[string]any{"status": "disabled"})
	require.Equal(t, http.StatusOK, st, "%+v", env.Error)
	data = adminGet(t, k, adminToken, "/api/v1/admin/users?status=disabled")
	items = data["items"].([]any)
	require.Len(t, items, 1)
	assert.Equal(t, "seek@example.com", items[0].(map[string]any)["email"])

	// 非法 status：400。
	st, _ = k.DoJSON("GET", "/api/v1/admin/users?status=banned", adminToken, nil)
	assert.Equal(t, http.StatusBadRequest, st)
}
