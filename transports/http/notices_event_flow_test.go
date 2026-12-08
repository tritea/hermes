// notice.updated 事件的黑盒用例（票 08，spec 4.7）：标记已读与挂起结束
// 的各条收尾路径（到点、指令续做、对端断开、用户点结束）都经真实路由、
// 真实装配与假时钟驱动（notices_flow_test.go 的同一套 harness）；GET
// /events 里出现 notice.updated（ref_id 正确、payload 带 read_at /
// hold_ended_at、不放正文）；幂等重标不再追加。
package http_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/internal/testkit"
	"git.podcode.net/podcode/hermes/model"
)

// noticeUpdatedEvents 取事件流里的全部 notice.updated（按 type 字面量过滤，
// 词汇未扩前该列表恒为空——这正是票 08 的 RED 断言点）。REST 走属主的
// Access Token（k.Token），API Token 只能上报 hook。轮询期间偶发的
// 非 200（SQLite 单写者下的瞬时忙）不在此处致命：由调用方的 Eventually
// 兜住，重试到窗口结束。
func noticeUpdatedEvents(k *testkit.Kit) ([]testkit.StreamEventView, int) {
	k.T.Helper()
	status, _, page := k.GetEvents(k.Token, "cursor=0")
	var updated []testkit.StreamEventView
	if status == http.StatusOK {
		for _, ev := range page.Events {
			if ev.Type == "notice.updated" {
				updated = append(updated, ev)
			}
		}
	}
	return updated, status
}

// heldStop 建值守用户并挂起一次 Stop：返回属主 Access Token、属主 ID、
// 会话行 ID、提醒行与挂起中的调用（收尾需要推进时钟或主动结束）。
func heldStop(t *testing.T, k *testkit.Kit, email, sessionKey string) (string, string, string, model.Notice, <-chan testkit.HookResult) {
	t.Helper()
	token, uid, sessionID := watchStopUser(t, k, email, sessionKey)
	done := postStopAsync(k, token, stopBody(sessionKey, false))
	var notice model.Notice
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ? AND claude_session_id = ?", uid, sessionID).First(&notice).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "挂起开始后必须创建提醒")
	return token, uid, sessionID, notice, done
}

// requireNoticeUpdatedFor 依次断言一条事件是本提醒的 notice.updated：
// ref_id 指向提醒行、hold_ended_at 非空、payload 不放正文。
func requireNoticeUpdatedFor(t *testing.T, k *testkit.Kit, noticeID string, wantCount int) []testkit.StreamEventView {
	t.Helper()
	var updated []testkit.StreamEventView
	var status int
	require.Eventually(t, func() bool {
		updated, status = noticeUpdatedEvents(k)
		return status == http.StatusOK && len(updated) == wantCount
	}, 2*time.Second, 10*time.Millisecond, "事件流里必须有 %d 条 notice.updated", wantCount)
	ev := updated[wantCount-1]
	assert.Equal(t, noticeID, ev.RefID, "ref_id 必须指向该提醒")
	assert.NotNil(t, ev.Payload["hold_ended_at"], "挂起结束的载荷必须带 hold_ended_at")
	_, hasBody := ev.Payload["body"]
	assert.False(t, hasBody, "事件载荷是摘要视图，不放正文")
	return updated
}

// TestNoticeEvent_UpdatedOnHoldExpiry 挂起到点：drainStop 驱动真实挂起
// 循环收尾，事件流出现 notice.updated。
func TestNoticeEvent_UpdatedOnHoldExpiry(t *testing.T) {
	k := testkit.New(t)
	_, _, sessionID, notice, done := heldStop(t, k, "notice-ev-expiry@example.com", "sess-ev-exp")
	drainStop(t, k, done)

	updated := requireNoticeUpdatedFor(t, k, notice.ID, 1)
	ev := updated[0]
	assert.Nil(t, ev.Payload["read_at"], "未读的提醒不带 read_at")
	sess, ok := ev.Payload["session"].(map[string]any)
	require.True(t, ok, "载荷与 notice.created 同形，必须带 session 块")
	assert.Equal(t, sessionID, sess["id"], "session 块的 id 是会话行 ID")
}

// TestNoticeEvent_UpdatedOnMarkRead 标已读：在到点事件之外再追加一条带
// read_at 的 notice.updated；已读再标（幂等）不再追加。
func TestNoticeEvent_UpdatedOnMarkRead(t *testing.T) {
	k := testkit.New(t)
	_, _, _, notice, done := heldStop(t, k, "notice-ev-read@example.com", "sess-ev-read")
	drainStop(t, k, done)

	var baseline []testkit.StreamEventView
	var baseStatus int
	require.Eventually(t, func() bool {
		baseline, baseStatus = noticeUpdatedEvents(k)
		return baseStatus == http.StatusOK && len(baseline) == 1
	}, 2*time.Second, 10*time.Millisecond, "到点事件应已有一条")

	status, _ := k.DoJSON(http.MethodPost, "/api/v1/notices/"+notice.ID+"/read", k.Token, nil)
	require.Equal(t, http.StatusNoContent, status)

	updated := requireNoticeUpdatedFor(t, k, notice.ID, 2)
	var readEv *testkit.StreamEventView
	for i := range updated {
		if updated[i].Payload["read_at"] != nil {
			readEv = &updated[i]
		}
	}
	require.NotNil(t, readEv, "标已读的事件必须带 read_at")
	assert.Equal(t, notice.ID, readEv.RefID)
	assert.NotNil(t, readEv.Payload["hold_ended_at"], "到点收尾在前，该提醒已带等待已结束时间")

	// 幂等：已读再标仍 204，但不再追加事件。
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/notices/"+notice.ID+"/read", k.Token, nil)
	require.Equal(t, http.StatusNoContent, status)
	var remaining []testkit.StreamEventView
	var remStatus int
	require.Eventually(t, func() bool {
		remaining, remStatus = noticeUpdatedEvents(k)
		return remStatus == http.StatusOK && len(remaining) == 2
	}, 2*time.Second, 10*time.Millisecond, "已读再标不得再追加事件")
}

// TestNoticeEvent_UpdatedOnEndHold 用户点“结束等待”（ADR-0011）：
// POST /notices/{id}/end 让挂起的 Stop 立即返回，并追加一条
// notice.updated；重复点结束（幂等未改行）不再追加。
func TestNoticeEvent_UpdatedOnEndHold(t *testing.T) {
	k := testkit.New(t)
	_, _, _, notice, done := heldStop(t, k, "notice-ev-end@example.com", "sess-ev-end")

	status, env := k.DoJSON(http.MethodPost, "/api/v1/notices/"+notice.ID+"/end", k.Token, nil)
	require.Equal(t, http.StatusNoContent, status, "%+v", env.Error)
	select {
	case res := <-done:
		assert.Equal(t, http.StatusOK, res.Status)
		assert.Equal(t, "{}", string(res.Body))
	case <-time.After(2 * time.Second):
		t.Fatal("结束等待必须让挂起的 Stop 立即返回")
	}

	updated := requireNoticeUpdatedFor(t, k, notice.ID, 1)
	assert.Nil(t, updated[0].Payload["read_at"], "结束等待不改变已读状态")

	// 幂等：再点一次“结束”仍 204，但不追加事件。
	status, _ = k.DoJSON(http.MethodPost, "/api/v1/notices/"+notice.ID+"/end", k.Token, nil)
	require.Equal(t, http.StatusNoContent, status)
	var afterRepeat []testkit.StreamEventView
	var repStatus int
	require.Eventually(t, func() bool {
		afterRepeat, repStatus = noticeUpdatedEvents(k)
		return repStatus == http.StatusOK && len(afterRepeat) == 1
	}, 2*time.Second, 10*time.Millisecond, "重复点结束不得再追加事件")
}

// TestNoticeEvent_UpdatedOnFollowupInstruction 指令续做：挂起期间经 REST
// 提交指令，挂起的 Stop 带指令续做（block 回应），同样追加一条
// notice.updated。
func TestNoticeEvent_UpdatedOnFollowupInstruction(t *testing.T) {
	k := testkit.New(t)
	_, _, sessionID, notice, done := heldStop(t, k, "notice-ev-followup@example.com", "sess-ev-followup")

	status, env := k.PostJSON("/api/v1/sessions/"+sessionID+"/instructions",
		map[string]string{"body": "把测试补完再停"})
	require.Equal(t, http.StatusCreated, status, "%+v", env.Error)
	select {
	case res := <-done:
		assert.Equal(t, http.StatusOK, res.Status)
		assert.Contains(t, string(res.Body), `"decision":"block"`)
	case <-time.After(2 * time.Second):
		t.Fatal("指令必须让挂起的 Stop 带指令续做")
	}

	updated := requireNoticeUpdatedFor(t, k, notice.ID, 1)
	assert.Nil(t, updated[0].Payload["read_at"], "指令续做不改变已读状态")
}

// TestNoticeEvent_UpdatedOnClientDisconnect 对端断开：挂起途中取消 hook
// 请求，服务端照常收尾（context.WithoutCancel 的登记路径）并追加一条
// notice.updated。
func TestNoticeEvent_UpdatedOnClientDisconnect(t *testing.T) {
	k := testkit.New(t)
	token, uid, sessionID := watchStopUser(t, k, "notice-ev-disc@example.com", "sess-ev-disc")

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		k.Base+"/api/v1/hooks/stop", bytes.NewReader(stopBody("sess-ev-disc", false)))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	raw := make(chan error, 1)
	go func() {
		resp, err := k.Client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		raw <- err
	}()

	// 挂起开始（提醒行已建）后取消：触发 holdStop 的对端断开收尾。
	var notice model.Notice
	require.Eventually(t, func() bool {
		return k.DB.Where("user_id = ? AND claude_session_id = ?", uid, sessionID).First(&notice).Error == nil
	}, 2*time.Second, 5*time.Millisecond, "挂起开始后必须创建提醒")
	cancel()
	select {
	case <-raw:
	case <-time.After(2 * time.Second):
		t.Fatal("取消后客户端请求必须返回")
	}

	requireNoticeUpdatedFor(t, k, notice.ID, 1)
}
