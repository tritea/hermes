// 票 15 的黑盒用例：全流程经生产装配（真实路由、真实仓储、临时库），
// 直接查库断言加密列是密文；保留期清理用假时钟推进驱动；日志卫生断言
// 捕获的 slog 输出里没有任何秘密。用例宿主是 testkit（testing.md 第 2 节）。
package app_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// 流程里要用到的秘密标记串：注册口令与决策附言。独特的字面量让
// “日志里不得出现”的断言不误报。
const (
	t15Password = "t15-password-secret"
	t15Message  = "t15-decision-note-secret"
)

// hookPayload 是 hook 上报用的 Bash 权限请求载荷：命令文本里带一个
// 独特的标记串，日志卫生断言用它确认载荷没进日志。
const hookPayload = `{"session_id":"t15-sess","cwd":"e:/x/t15","tool_name":"Bash",
 "tool_input":{"command":"t15-secret-command --flag","description":"demo"}}`

// heldCall 在后台上报一条 PermissionRequest：返回结果通道与请求 ID 的
// 取法（轮询属主的 pending 请求行）。
func heldCall(k *testkit.Kit, token string) chan testkit.HookResult {
	held := make(chan testkit.HookResult, 1)
	go func() { held <- k.PostHookRaw(token, "permission-request", []byte(hookPayload)) }()
	return held
}

// waitRequestID 轮询到该用户出现一条 pending 请求，返回其 ID。
func waitRequestID(t *testing.T, k *testkit.Kit, uid string) string {
	t.Helper()
	var req model.Request
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ? AND status = ?", uid, model.RequestStatusPending).
			First(&req).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "pending 请求必须出现")
	return req.ID
}

// runFullFlow 走完 register → hook → decide → detail 一整条生产路径，
// 返回用户 ID、请求 ID、决策附言与答案标记串。
func runFullFlow(t *testing.T, k *testkit.Kit) (uid, requestID, apiToken string) {
	t.Helper()
	email := "t15-" + k.Clock.Now().Format("150405.000000000") + "@example.com"
	// 引导用户先建（第一个用户出现之前网页注册保持关闭），
	// 然后走真实的注册 → 收码 → 验证登录。
	k.AddAdminUser("t15-bootstrap@example.com", t15Password, "admin")
	status, _ := k.Register(email, t15Password)
	require.Equal(t, http.StatusAccepted, status, "注册被拒: 引导用户必须先建")
	code := k.Mail.LastCode()
	require.Len(t, code, 6)
	status, _ = k.VerifyEmail(email, code)
	require.Equal(t, http.StatusOK, status, "验证后必须已登录")
	uid = userIDByEmail(t, k, email)

	// 登记 hook 上报需要的 API Token。
	accessBefore := k.Token
	apiToken = k.CreateAPIToken("t15 的本机")
	require.NotEmpty(t, apiToken)
	k.Token = accessBefore // 决策接口用 Access Token，不切走登录态

	// hook：PermissionRequest 挂起等待远程决策。
	held := heldCall(k, apiToken)
	requestID = waitRequestID(t, k, uid)
	status, env := k.PostJSON("/api/v1/requests/"+requestID+"/decision",
		map[string]any{"type": "deny", "message": t15Message})
	require.Equal(t, http.StatusOK, status, "决策必须成功: %+v", env.Error)
	res := <-held
	require.Equal(t, http.StatusOK, res.Status)
	return uid, requestID, apiToken
}

// userIDByEmail 按邮箱查用户 ID。
func userIDByEmail(t *testing.T, k *testkit.Kit, email string) string {
	t.Helper()
	var row model.User
	require.NoError(t, k.DB.Where("email = ?", email).First(&row).Error)
	return row.ID
}

// rawColumn 直查一列的原始字节。
func rawColumn(t *testing.T, k *testkit.Kit, query string, arg any) []byte {
	t.Helper()
	var blob []byte
	require.NoError(t, k.DB.Raw(query, arg).Row().Scan(&blob))
	return blob
}

// requireCiphertext 断言原始列字节是密文：不含明文标记，带布局头
// （版本字节 1 + keyID 长度 + keyID）。
func requireCiphertext(t *testing.T, blob []byte, marker, keyID string) {
	t.Helper()
	require.NotEmpty(t, blob)
	assert.NotContains(t, string(blob), marker, "列里不能有明文片段")
	require.GreaterOrEqual(t, len(blob), 2)
	assert.Equal(t, byte(1), blob[0], "版本字节为 1")
	idLen := int(blob[1])
	require.GreaterOrEqual(t, idLen, 1)
	assert.Equal(t, keyID, string(blob[2:2+idLen]), "keyID 进布局头")
}

// TestBlackbox_EncryptionAtRest 全流程后直接查库：requests 的正文与
// 决策附言是密文；API 详情读回的是明文（票 15 验收第 3 条）。
func TestBlackbox_EncryptionAtRest(t *testing.T) {
	k := testkit.New(t)
	cfg := k.Config()
	_, requestID, _ := runFullFlow(t, k)

	// 原始列：密文 + 布局头 + 激活编号。
	requireCiphertext(t, rawColumn(t, k, "SELECT content FROM requests WHERE id = ?", requestID), "t15-secret-command", cfg.Crypto.ActiveKey)
	requireCiphertext(t, rawColumn(t, k, "SELECT decision_message FROM requests WHERE id = ?", requestID), t15Message, cfg.Crypto.ActiveKey)

	// API 详情：读回明文（round-trip）。
	status, env := k.DoJSON(http.MethodGet, "/api/v1/requests/"+requestID, k.Token, nil)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	var data struct {
		Content  json.RawMessage `json:"content"`
		Decision struct {
			Message string `json:"message"`
		} `json:"decision"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &data))
	assert.Contains(t, string(data.Content), "t15-secret-command", "详情的正文是明文")
	assert.Equal(t, t15Message, data.Decision.Message, "详情的附言是明文")
}

// TestBlackbox_RetentionCleanup 假时钟推进驱动清理循环（system-design 1.4）：
// 7 天内容置空保元数据、事件流与会话审计整行删；abandoned 兜底把等待
// 窗口已过 2 分钟的 pending 标走；API 详情的内容为空但元数据保留。
func TestBlackbox_RetentionCleanup(t *testing.T) {
	k := testkit.New(t)
	k.NewUser("t15-retention@example.com", "password-123") // API 详情断言要登录态
	uid := userIDByEmail(t, k, "t15-retention@example.com")
	now := k.Clock.Now()

	// 种到期与未到期的行：请求（带正文）、提醒（带正文）、入口记录、
	// 事件流、已结束会话、审计。清理直接按列与整行进行，不需要解密。
	// 详情视图联着会话行再联上报 Token：给属主种一个还在用的会话与
	// 它的 Token 行，详情才查得到。
	require.NoError(t, k.DB.Create(&model.APIToken{
		ID: "tok-view", UserID: uid, Name: "t15 的本机",
		PublicID: "t15viewpub12", SecretHash: []byte("x"),
		Purpose: model.APITokenPurposeHooks, CreatedAt: now,
	}).Error)
	require.NoError(t, k.DB.Create(&model.ClaudeSession{
		ID: "sess-1", UserID: uid, APITokenID: "tok-view", SessionKey: "sk-view",
		State: model.ClaudeSessionStateRunning, FirstSeenAt: now, CreatedAt: now,
	}).Error)
	old := now.Add(-8 * 24 * time.Hour)
	req := model.Request{
		ID: "t15-old-req", UserID: uid, ClaudeSessionID: "sess-1",
		Kind: model.RequestKindPermission, Status: model.RequestStatusExpired,
		HookEvent: model.HookEventPermissionRequest, ToolName: "Bash",
		Summary: "t15-old-summary", Content: []byte(`{"command":"old"}`),
		DecisionMessage: []byte("旧附言"), CreatedAt: old,
	}
	require.NoError(t, k.DB.Create(&req).Error)
	freshReq := model.Request{
		ID: "t15-new-req", UserID: uid, ClaudeSessionID: "sess-1",
		Kind: model.RequestKindPermission, Status: model.RequestStatusPending,
		HookEvent: model.HookEventPermissionRequest, ToolName: "Bash",
		Summary: "t15-new-summary", Content: []byte(`{"command":"new"}`),
		CreatedAt: now,
	}
	require.NoError(t, k.DB.Create(&freshReq).Error)
	require.NoError(t, k.DB.Create(&model.Notice{
		ID: "t15-old-notice", UserID: "u1", ClaudeSessionID: "sess-1",
		Kind: model.NoticeKindTurnFinished, Title: "旧提醒",
		Body: []byte("旧正文"), CreatedAt: old,
	}).Error)
	require.NoError(t, k.DB.Create(&model.HookEvent{
		ID: "t15-old-hook", UserID: "u1", APITokenID: "tok-1",
		Event: model.HookEventUserPromptSubmit, Outcome: model.HookOutcomePassed,
		CreatedAt: old,
	}).Error)
	require.NoError(t, k.DB.Create(&model.UserEvent{
		UserID: "u1", Seq: 1, Type: string(model.UserEventSessionUpdated), CreatedAt: old,
	}).Error)
	sessOld := now.Add(-31 * 24 * time.Hour)
	ended := sessOld.Add(time.Hour)
	require.NoError(t, k.DB.Create(&model.ClaudeSession{
		ID: "t15-old-sess", UserID: "u1", APITokenID: "tok-1", SessionKey: "sk-1",
		State: model.ClaudeSessionStateEnded, LastEventAt: &ended, EndedAt: &ended,
		FirstSeenAt: sessOld, CreatedAt: sessOld,
	}).Error)
	require.NoError(t, k.DB.Create(&model.AuditEntry{
		ID: "t15-old-audit", Action: model.AuditAuthLogin, CreatedAt: now.Add(-181 * 24 * time.Hour),
	}).Error)

	// abandoned 兜底：等待窗口已过去 3 分钟的 pending。
	stale := freshReq
	staleWait := now.Add(-3 * time.Minute)
	stale.ID = "t15-stale-req"
	stale.Content = []byte(`{"command":"stale"}`)
	stale.WaitUntil = &staleWait
	require.NoError(t, k.DB.Create(&stale).Error)

	// 推进 1 小时：保留期清理与 abandoned 兜底都跑完（异步 goroutine，
	// 用 Eventually 等清理落地）。
	k.Clock.Advance(time.Hour)

	// 内容置空、元数据保留。
	var row model.Request
	require.Eventually(t, func() bool {
		if err := k.DB.Where("id = ?", "t15-old-req").First(&row).Error; err != nil {
			return false
		}
		return row.Content == nil && row.DecisionMessage == nil
	}, 2*time.Second, 5*time.Millisecond, "到期正文与附言置空")
	assert.Equal(t, "t15-old-summary", row.Summary, "元数据保留")
	assert.Equal(t, uid, row.UserID, "属主保留")
	// 未到期的不动。
	row = model.Request{} // 复用的结构体带着主键会被 First 当成查询条件
	require.NoError(t, k.DB.Where("id = ?", "t15-new-req").First(&row).Error)
	require.NotNil(t, row.Content, "未到期的正文不动")

	var notice model.Notice
	require.Eventually(t, func() bool {
		if err := k.DB.Where("id = ?", "t15-old-notice").First(&notice).Error; err != nil {
			return false
		}
		return notice.Body == nil
	}, 2*time.Second, 5*time.Millisecond, "到期提醒正文置空")
	assert.Equal(t, "旧提醒", notice.Title, "提醒元数据保留")

	// 事件流、会话、审计整行删。
	require.Eventually(t, func() bool {
		return countRowsOf(t, k, &model.HookEvent{}, "id = ?", "t15-old-hook") == 0 &&
			countRowsOf(t, k, &model.UserEvent{}, "user_id = ? AND seq = ?", "u1", 1) == 0 &&
			countRowsOf(t, k, &model.ClaudeSession{}, "id = ?", "t15-old-sess") == 0 &&
			countRowsOf(t, k, &model.AuditEntry{}, "id = ?", "t15-old-audit") == 0
	}, 2*time.Second, 5*time.Millisecond, "到期的入口记录、事件流、会话与审计被删")

	// abandoned 兜底：超过 2 分钟的 pending 被标走，回应记 none。
	require.Eventually(t, func() bool {
		row = model.Request{} // 同上：清掉主键再查
		if err := k.DB.Where("id = ?", "t15-stale-req").First(&row).Error; err != nil {
			return false
		}
		return row.Status == model.RequestStatusAbandoned
	}, 2*time.Second, 5*time.Millisecond, "超过宽限的 pending 被标为 abandoned")
	assert.Equal(t, model.ResponseStatusNone, row.ResponseStatus)

	// API 详情：内容为空但元数据保留（票 15 验收第 5 条的 API 面）。
	var detail struct {
		Content  json.RawMessage `json:"content"`
		Summary  string          `json:"summary"`
		Decision json.RawMessage `json:"decision"`
	}
	status, env := k.DoJSON(http.MethodGet, "/api/v1/requests/t15-old-req", k.Token, nil)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	require.NoError(t, json.Unmarshal(env.Data, &detail))
	assert.Equal(t, "null", string(detail.Content), "详情的正文是 JSON null")
	assert.Equal(t, "t15-old-summary", detail.Summary, "详情的元数据保留")
	assert.Equal(t, "null", string(detail.Decision), "已置空的决策是 null")
}

// countRowsOf 数表里满足条件的行数。
func countRowsOf(t *testing.T, k *testkit.Kit, table any, query string, args ...any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, k.DB.Model(table).Where(query, args...).Count(&n).Error)
	return n
}

// TestBlackbox_LogHygiene 全流程后断言捕获的 slog 输出里没有任何秘密：
// 口令、hook 载荷内容、决策附言（解密内容）、API Token 明文与 Access
// Token（票 15 验收第 4 条）。
func TestBlackbox_LogHygiene(t *testing.T) {
	rec := testkit.NewLogRecorder()
	k := testkit.New(t, testkit.Options{Log: rec.Logger()})
	_, _, apiToken := runFullFlow(t, k)
	access := k.Token
	require.NotEmpty(t, access, "全流程结束应保持登录态")

	out := rec.Output()
	require.NotEmpty(t, out, "日志捕获必须是工作的（空输出是假通过）")
	assert.Contains(t, out, "/api/v1/requests", "访问日志应出现请求路径（捕获工作正常的旁证）")

	for _, secret := range []string{
		t15Password,          // 口令
		"t15-secret-command", // hook 载荷：命令文本
		"t15-sess",           // hook 载荷：session_id
		t15Message,           // 决策附言（解密内容）
		apiToken,             // API Token 明文
		access,               // Access Token
	} {
		assert.NotContains(t, out, secret, "日志不得出现 %q", secret)
	}
}
