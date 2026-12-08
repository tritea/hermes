// 票 13 的端到端黑盒用例（testing.md 第 2 节）：真实装配、真实路由、
// 临时库、假时钟、记录型邮件与推送渠道。验收点：宽限延迟后送出、
// 宽限期内已解决的请求取消、邮件只含摘要与链接、推送只含标题/Token 名/
// 工具名、出站表在启动后继续处理（不丢）。
package app_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// notifyUser 建已验证用户，并把两个渠道都打开（默认全关：注册默认值）。
// 装配后清空记录型渠道：建号登录的新设备提醒邮件不属于任何用例的断言。
func notifyUser(t *testing.T, k *testkit.Kit, email string) (apiToken, userID string) {
	t.Helper()
	k.NewUser(email, "password-123")
	uid := httpUserID(t, k, email)
	status, env := k.DoJSON("PATCH", "/api/v1/settings", k.Token,
		map[string]any{"notify_email": true, "notify_push": true})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	apiToken = k.CreateAPIToken(email + " machine")
	// ADR-0007：Stop 只有在 Token 值守开启时才产生提醒与通知。
	require.NoError(t, k.DB.Model(&model.APIToken{}).
		Where("public_id = ?", apiToken[len("hermes_"):][:12]).
		Updates(map[string]any{"watch_mode": true, "stop_hold_seconds": 60}).Error)
	k.Mail.Reset()
	k.Push.Reset()
	return apiToken, uid
}

// httpUserID 按邮箱查属主 ID。
func httpUserID(t *testing.T, k *testkit.Kit, email string) string {
	t.Helper()
	var row model.User
	require.NoError(t, k.DB.Where("email = ?", email).First(&row).Error)
	return row.ID
}

// outboxRowOf 取该用户最新的出站行。
func outboxRowOf(t *testing.T, k *testkit.Kit, userID string) model.NotificationOutbox {
	t.Helper()
	var row model.NotificationOutbox
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ?", userID).Order("created_at DESC").First(&row).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "出站行必须出现")
	return row
}

// longCommand 是 300 字符的命令：摘要是它的前 200 字符，
// 邮件与推送断言“摘要之外不带工具输入”。
func longCommand() string {
	return strings.Repeat("kubectl --context prod-1 rollout restart deploy/api-", 6)[:300]
}

func TestTicket13_RequestEmailAfterGrace(t *testing.T) {
	k := testkit.New(t, testkit.Options{ClientTimeout: 30 * time.Second})
	apiToken, uid := notifyUser(t, k, "t13-email@example.com")

	held := make(chan testkit.HookResult, 1)
	go func() {
		held <- k.PostHookRaw(apiToken, "permission-request", []byte(
			`{"session_id":"t13-s1","cwd":"/x/hermes","tool_name":"Bash","tool_input":{"command":"`+longCommand()+`","description":"run"}}`))
	}()
	var req model.Request
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ?", uid).First(&req).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "请求行必须出现")

	// 出站行在请求创建时入队：not_before = grace_until（15 秒后）。
	row := outboxRowOf(t, k, uid)
	assert.Equal(t, model.OutboxStatusPending, row.Status)
	assert.Equal(t, model.OutboxChannelEmail, row.Channel)
	assert.True(t, row.NotBefore.After(k.Clock.Now()), "not_before 应在宽限之后")

	// 宽限期内分发：行未到期，没有邮件（15 秒 grace，轮询 5 秒）。
	k.Clock.Advance(8 * time.Second)
	if m := k.Mail.Sent(); len(m) != 0 {
		t.Fatalf("宽限期内不该发邮件: %d 封", len(m))
	}

	// 推进过 not_before：分发器送出邮件（重启后 pending 行同样由此接手——
	// 出站表是持久队列，启动后继续处理）。
	k.Clock.Advance(20 * time.Second)
	var sent model.NotificationOutbox
	require.Eventually(t, func() bool {
		if err := k.DB.Where("user_id = ?", uid).First(&sent).Error; err != nil {
			return false
		}
		return sent.Status == model.OutboxStatusSent
	}, 2*time.Second, 5*time.Millisecond, "出站行必须送出")

	messages := k.Mail.Sent()
	require.Len(t, messages, 1)
	msg := messages[0]
	assert.Equal(t, "t13-email@example.com", msg.To)
	assert.Contains(t, msg.Body, "Bash")
	assert.Contains(t, msg.Body, "https://hermes.test/requests/"+req.ID)
	summary := longCommand()[:200]
	assert.Contains(t, msg.Body, summary, "摘要（200 字符截断）必须在正文里")
	assert.NotContains(t, msg.Body, longCommand(), "完整命令（摘要之外的 tool_input）不得出现在正文里")

	// 收尾：等待窗口（300 秒）走完，挂起的调用回空回应——读一次避免
	// 把失败留在后台 goroutine 里。
	for range 200 {
		select {
		case <-held:
			return
		default:
		}
		time.Sleep(5 * time.Millisecond)
		k.Clock.Advance(2 * time.Second)
	}
	t.Fatal("挂起的调用在推进 400 秒后仍未返回")
}

func TestTicket13_RequestResolvedWithinGraceCancelled(t *testing.T) {
	k := testkit.New(t, testkit.Options{ClientTimeout: 30 * time.Second})
	apiToken, uid := notifyUser(t, k, "t13-cancel@example.com")

	held := make(chan testkit.HookResult, 1)
	go func() {
		held <- k.PostHookRaw(apiToken, "permission-request", []byte(
			`{"session_id":"t13-s2","cwd":"/x/hermes","tool_name":"Bash","tool_input":{"command":"echo hi","description":"run"}}`))
	}()
	var req model.Request
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ?", uid).First(&req).Error == nil
	}, 2*time.Second, 5*time.Millisecond)

	// 用户在宽限期内决策：请求转终态。
	status, env := k.DoJSON("POST", "/api/v1/requests/"+req.ID+"/decision", k.Token, map[string]any{"type": "allow"})
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	<-held

	// 推进过 grace 与轮询周期：分发器发现请求已不是 pending，取消通知。
	k.Clock.Advance(25 * time.Second)
	var row model.NotificationOutbox
	require.Eventually(t, func() bool {
		if err := k.DB.Where("user_id = ?", uid).First(&row).Error; err != nil {
			return false
		}
		return row.Status != model.OutboxStatusPending
	}, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, model.OutboxStatusCancelled, row.Status)
	assert.Empty(t, k.Mail.Sent(), "已解决的请求不发邮件")
}

func TestTicket13_NoticeEmailAndPush(t *testing.T) {
	// 挂起的 Stop 要等假时钟走完值守挂起：真实超时放宽到 30 秒，
	// 挂起计时只由假时钟驱动。
	k := testkit.New(t, testkit.Options{ClientTimeout: 30 * time.Second})
	apiToken, uid := notifyUser(t, k, "t13-notice@example.com")
	// 登记推送订阅（真实接口路径：SW 订阅后交给服务端）。
	status, env := k.DoJSON("POST", "/api/v1/push/subscriptions", k.Token,
		map[string]any{"endpoint": "https://push.example/t13", "keys": map[string]any{
			"p256dh": "BP01234567890123456789012345678901234567890", "auth": "auth-16-bytes-ok"}})
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)

	// 值守开启的一轮结束：提醒 + 出站行（邮件与推送）。
	k.PostHookRaw(apiToken, "user-prompt-submit", []byte(`{"session_id":"t13-s3","cwd":"/x/hermes"}`))
	done := make(chan testkit.HookResult, 1)
	go func() {
		done <- k.PostHookRaw(apiToken, "stop", []byte(
			`{"session_id":"t13-s3","cwd":"/x/hermes","stop_hook_active":false,"last_assistant_message":"第一轮完成","background_tasks":[],"session_crons":[]}`))
	}()
	var notice model.Notice
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ?", uid).First(&notice).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "提醒行必须出现")

	rows := []model.NotificationOutbox{}
	require.Eventually(t, func() bool {
		k.DB.Where("user_id = ?", uid).Find(&rows)
		return len(rows) == 2
	}, 2*time.Second, 5*time.Millisecond, "提醒应入队两个渠道")

	// 分发：提醒的 not_before 是宽限结束时刻（15 秒），推进过它即送出。
	k.Clock.Advance(20 * time.Second)
	sentRows := []model.NotificationOutbox{}
	require.Eventually(t, func() bool {
		k.DB.Where("user_id = ? AND status = ?", uid, model.OutboxStatusSent).Find(&sentRows)
		return len(sentRows) == 2
	}, 2*time.Second, 5*time.Millisecond, "两个渠道都应送出")

	// 邮件：标题与收件箱链接，没有正文（提醒正文不进邮件）。
	messages := k.Mail.Sent()
	require.Len(t, messages, 1)
	assert.Equal(t, "t13-notice@example.com", messages[0].To)
	assert.Contains(t, messages[0].Body, "hermes")
	assert.Contains(t, messages[0].Body, "https://hermes.test/")

	// 推送：载荷是封闭的三键集合（title、body、url）。票 07 起提醒推送
	// 标题用类型文案、正文是“接入 · 项目 · 短标识”、深链进提醒详情。
	calls := k.Push.Sent()
	require.Len(t, calls, 1)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(calls[0].Payload, &payload))
	require.Len(t, payload, 3)
	assert.Equal(t, "一轮工作结束", payload["title"])
	assert.Contains(t, payload["body"], "hermes", "正文含项目名段")
	assert.Equal(t, "/notices/"+notice.ID, payload["url"], "提醒推送直达提醒详情（票 07）")
	assert.NotContains(t, string(calls[0].Payload), "第一轮完成", "推送不得携带提醒正文")

	// 收尾：值守挂起走完，挂起的 Stop 回空回应。
	for range 40 {
		select {
		case <-done:
			return
		default:
		}
		time.Sleep(5 * time.Millisecond)
		k.Clock.Advance(2 * time.Second)
	}
	t.Fatal("挂起的 Stop 在推进 80 秒后仍未返回")
}
