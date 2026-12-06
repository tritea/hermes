// 推送渠道用例：载荷只含标题、Token 名与工具名（票 13 验收），
// 404/410 禁用订阅，渠道开关生效，没有订阅的行取消。
package notify

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

// pushOn 把测试用户的设置改成邮件与推送都开。
func pushOn(h *harness) {
	h.set.byUser[testUser] = emailOn(true)
}

func TestDispatch_PushPayloadSummaryFree(t *testing.T) {
	h := newHarness(t)
	pushOn(h)
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	h.clk.Advance(20 * time.Second)
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	if res.Sent != 2 { // 邮件 + 推送
		t.Fatalf("期望 sent=2（两渠道），得到 %+v", res)
	}
	if len(h.push.sent) != 1 {
		t.Fatalf("期望 1 次推送，得到 %d", len(h.push.sent))
	}
	call := h.push.sent[0]
	var payload map[string]any
	if err := json.Unmarshal(call.payload, &payload); err != nil {
		t.Fatalf("载荷不是合法 JSON: %v", err)
	}
	// 键的封闭集合：title、body、url 之外什么都没有。
	if len(payload) != 3 || payload["title"] == nil || payload["body"] == nil || payload["url"] == nil {
		t.Fatalf("载荷键不是封闭的三键集合: %v", payload)
	}
	// 标题是工具名，正文是 Token 名；摘要（含命令文本）不得出现。
	if payload["title"] != "Bash" {
		t.Fatalf("标题应是工具名: %v", payload["title"])
	}
	if payload["body"] != "工作笔记本" {
		t.Fatalf("正文应是 Token 名: %v", payload["body"])
	}
	if payload["url"] != "/requests/"+testReq {
		t.Fatalf("深链不对: %v", payload["url"])
	}
	if strings.Contains(string(call.payload), "npm install left-pad") {
		t.Fatalf("推送载荷含摘要文本: %s", call.payload)
	}
	if call.sub.Endpoint != "https://push.example/abc" {
		t.Fatalf("订阅 endpoint 不对: %+v", call.sub)
	}
}

func TestDispatch_PushNoticePayload(t *testing.T) {
	h := newHarness(t)
	pushOn(h)
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueNoticeNotification(context.Background(), testUser, testNotice); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	if res.Sent != 2 {
		t.Fatalf("提醒通知默认立即送出: %+v", res)
	}
	var payload map[string]any
	if err := json.Unmarshal(h.push.sent[len(h.push.sent)-1].payload, &payload); err != nil {
		t.Fatalf("载荷不是合法 JSON: %v", err)
	}
	if payload["title"] != "hermes" || payload["url"] != "/sessions/"+testSession {
		t.Fatalf("提醒推送载荷不对: %v", payload)
	}
}

func TestDispatch_PushSubscriptionGoneDisables(t *testing.T) {
	h := newHarness(t)
	pushOn(h)
	h.push.gone = map[string]bool{"https://push.example/abc": true}
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueNoticeNotification(context.Background(), testUser, testNotice); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	if res.Sent != 1 || res.Failed != 0 { // 邮件成功，推送全 gone 记一次失败
		t.Fatalf("推送全 gone 应按失败计: %+v", res)
	}
	if len(h.subs.disabled) != 1 || h.subs.disabled[0] != "https://push.example/abc" {
		t.Fatalf("gone 的订阅应被禁用: %v", h.subs.disabled)
	}
}

func TestDispatch_PushDisabledInSettingsOnlyAffectsPush(t *testing.T) {
	h := newHarness(t) // 邮件开、推送关
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueNoticeNotification(context.Background(), testUser, testNotice); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	// 入队时推送关：只有 email 行。现在把推送行手工塞进队列，
	// 分发时设置里推送已关——只取消推送行，邮件照发（渠道开关生效）。
	h.outbox.rows = append(h.outbox.rows, model.NotificationOutbox{
		ID: "out-push-off", UserID: testUser, Channel: model.OutboxChannelPush,
		Kind: model.OutboxKindNoticeFinished, RefType: model.OutboxRefTypeNotice,
		RefID: testNotice, NotBefore: h.clk.Now(), Status: model.OutboxStatusPending,
		CreatedAt: h.clk.Now(),
	})
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	if res.Sent != 1 || res.Cancelled != 1 {
		t.Fatalf("关推送只应影响推送行: %+v", res)
	}
	if len(h.push.sent) != 0 {
		t.Fatalf("推送关时不应发推送: %d", len(h.push.sent))
	}
	if len(h.mail.messages) != 1 {
		t.Fatalf("关推送不应影响邮件: %d", len(h.mail.messages))
	}
}

func TestDispatch_PushWithoutSubscriptionCancelled(t *testing.T) {
	h := newHarness(t)
	pushOn(h)
	h.subs.subs[testUser] = nil // 订阅在入队后才消失
	h.outbox.rows = append(h.outbox.rows, model.NotificationOutbox{
		ID: "out-push-nosub", UserID: testUser, Channel: model.OutboxChannelPush,
		Kind: model.OutboxKindNoticeFinished, RefType: model.OutboxRefTypeNotice,
		RefID: testNotice, NotBefore: h.clk.Now(), Status: model.OutboxStatusPending,
		CreatedAt: h.clk.Now(),
	})
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	if res.Cancelled != 1 || len(h.push.sent) != 0 {
		t.Fatalf("没有可用订阅的行应取消: %+v", res)
	}
}

func TestEnqueue_BothChannelsOff_NoRows(t *testing.T) {
	h := newHarness(t)
	h.set.byUser[testUser] = &model.UserSettings{}
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	if len(h.outbox.rows) != 0 {
		t.Fatalf("渠道全关不应产生行: %d", len(h.outbox.rows))
	}
}

func TestEnqueue_PushRequiresActiveSubscription(t *testing.T) {
	h := newHarness(t)
	pushOn(h)
	h.subs.subs[testUser] = nil // 开着开关但没有订阅：不入队推送行
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	if len(h.outbox.rows) != 1 || h.outbox.rows[0].Channel != model.OutboxChannelEmail {
		t.Fatalf("无订阅时只应有 email 行: %+v", h.outbox.rows)
	}
}
