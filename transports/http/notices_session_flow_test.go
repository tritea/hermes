// 提醒带会话摘要块的黑盒用例（票 03，spec 4.5 与第 8 节拍板）：GET
// /notices 列表条目、GET /notices/{id} 详情与 notice.created 事件载荷都带
// session 块 {id, display_name, short_key, sub_agent, exists}，字段取自
// 会话行（display_name 标题优先、short_key 4 位）。会话行已被到期清理时
// exists=false、其余字段为空串/false，接口照常 200 不 500。session_id
// 保留不动。
package http_test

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

// noticeSessionBlock 拼期望的 session 块（票 03 设计定稿的五个键）。
func noticeSessionBlock(id, displayName, shortKey string, sub, exists bool) map[string]any {
	return map[string]any{
		"id":           id,
		"display_name": displayName,
		"short_key":    shortKey,
		"sub_agent":    sub,
		"exists":       exists,
	}
}

// noticeSessionOf 取条目里的 session 块。
func noticeSessionOf(t *testing.T, item map[string]any) map[string]any {
	t.Helper()
	sess, ok := item["session"].(map[string]any)
	require.True(t, ok, "提醒条目必须带 session 块（票 03）：%v", item)
	return sess
}

// titledNoticeUser 建值守用户并登记一个带标题的会话（watchStopUser 之后
// 补一次带 session_title 的提示词提交，标题落在同一会话行上）。
func titledNoticeUser(t *testing.T, k *testkit.Kit, email, sessionKey, title string) (token, uid, sessionID string) {
	t.Helper()
	token, uid, sessionID = watchStopUser(t, k, email, sessionKey)
	res := k.PostHook(token, "user-prompt-submit", map[string]any{
		"session_id": sessionKey, "cwd": "/x/hermes", "session_title": title,
	})
	require.Equal(t, http.StatusOK, res.Status, "%s", res.Body)
	return token, uid, sessionID
}

// TestNoticesFlow_SessionBlock 提醒的列表条目、详情与 notice.created 事件
// 载荷带同一 session 块（票 03）：字段取自会话行，display_name 标题优先、
// short_key 取 session_key 末 4 位、session_id 保留不动。
func TestNoticesFlow_SessionBlock(t *testing.T) {
	k := testkit.New(t)
	// 会话键 sess-notice-a1b2c3d4 → 短标识 c3d4；标题“修复登录页”优先于
	// 项目名 hermes。
	token, uid, sessionID := titledNoticeUser(t, k, "notice-sess@example.com", "sess-notice-a1b2c3d4", "修复登录页")
	want := noticeSessionBlock(sessionID, "修复登录页", "c3d4", false, true)

	done := postStopAsync(k, token, stopBody("sess-notice-a1b2c3d4", false))
	var notice model.Notice
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ? AND claude_session_id = ?", uid, sessionID).First(&notice).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "挂起开始后必须创建提醒")
	// 先收尾挂起的 Stop 再断言：断言失败不能让挂着的调用拖住测试服务器
	// 关闭（notices_flow_test.go 的 TestNoticeDetail_Get 同一教训）。挂起
	// 收尾只补 hold_ended_at，不影响本票断言的 session 块。
	drainStop(t, k, done)

	// 列表条目：session 块五个键齐全、取值来自会话行；session_id 保留。
	status, env := k.DoJSON(http.MethodGet, "/api/v1/notices?page=1&limit=20", k.Token, nil)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	var data struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &data))
	require.Len(t, data.Items, 1)
	item := data.Items[0]
	assert.Equal(t, want, noticeSessionOf(t, item), "列表条目的 session 块与会话行一致")
	assert.Equal(t, sessionID, item["session_id"], "session_id 保留不动")

	// 详情：与列表条目带同一 session 块。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/notices/"+notice.ID, k.Token, nil)
	require.Equal(t, http.StatusOK, status, "%+v", env.Error)
	var detail map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &detail))
	assert.Equal(t, want, noticeSessionOf(t, detail), "详情的 session 块与列表条目一致")

	// notice.created 事件：GET /events 轮询里的载荷也带同一 session 块，
	// 摘要视图仍不放正文。
	status, env, page := k.GetEvents(k.Token, "cursor=0")
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, env.Error)
	var found bool
	for _, ev := range page.Events {
		if ev.Type == string(model.UserEventNoticeCreated) && ev.RefID == notice.ID {
			found = true
			assert.Equal(t, want, noticeSessionOf(t, ev.Payload), "事件载荷的 session 块与 REST 条目一致")
			assert.Equal(t, sessionID, ev.Payload["session_id"], "事件载荷的 session_id 保留")
			_, hasBody := ev.Payload["body"]
			assert.False(t, hasBody, "事件载荷是摘要视图，不放正文")
		}
	}
	assert.True(t, found, "事件流里必须有这条提醒的 notice.created")
}

// TestNoticesFlow_SessionBlockAfterCleanup 会话行被到期清理后（已结束 30
// 天），提醒行还在：session 块只带会话 ID，exists=false、其余为空值
// （spec 第 9 节），列表与详情都照常 200 不 500。
func TestNoticesFlow_SessionBlockAfterCleanup(t *testing.T) {
	k := testkit.New(t)
	// 会话键 sess-gone-88aa11bb → 存在时短标识是 11bb；清理后为空串。
	token, uid, sessionID := watchStopUser(t, k, "notice-gone@example.com", "sess-gone-88aa11bb")
	done := postStopAsync(k, token, stopBody("sess-gone-88aa11bb", false))
	var notice model.Notice
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ? AND claude_session_id = ?", uid, sessionID).First(&notice).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "挂起开始后必须创建提醒")
	drainStop(t, k, done)

	// 模拟到期清理：会话行没了，提醒行还在。
	require.NoError(t, k.DB.Where("id = ?", sessionID).Delete(&model.ClaudeSession{}).Error)

	want := noticeSessionBlock(sessionID, "", "", false, false)

	// 列表：200，空块五个键齐全。
	status, env := k.DoJSON(http.MethodGet, "/api/v1/notices?page=1&limit=20", k.Token, nil)
	require.Equal(t, http.StatusOK, status, "会话行清理后列表不得 500：%+v", env.Error)
	var data struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &data))
	require.Len(t, data.Items, 1)
	assert.Equal(t, want, noticeSessionOf(t, data.Items[0]), "清理后的列表条目只带 id 的空块")

	// 详情：200，同样的空块。
	status, env = k.DoJSON(http.MethodGet, "/api/v1/notices/"+notice.ID, k.Token, nil)
	require.Equal(t, http.StatusOK, status, "会话行清理后详情不得 500：%+v", env.Error)
	var detail map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &detail))
	assert.Equal(t, want, noticeSessionOf(t, detail), "清理后的详情只带 id 的空块")
	assert.Equal(t, sessionID, detail["session_id"], "session_id 保留不动")
}
