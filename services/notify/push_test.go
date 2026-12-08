// 推送渠道用例（ADR-0012）：推送按设备订阅，账号级 notify_push 不再
// 参与任何判定——载荷只含标题、Token 名与工具名（票 13 验收），
// 404/410 禁用订阅，没有可用订阅的行取消。
package notify

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

// pushOnly 把设置改成两个账号级开关都关：推送只看订阅，与设置无关。
func pushOnly(h *harness) {
	h.set.byUser[testUser] = &model.UserSettings{}
}

func TestDispatch_PushPayloadSummaryFree(t *testing.T) {
	h := newHarness(t)
	pushOnly(h)
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	h.clk.Advance(20 * time.Second)
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	if res.Sent != 1 { // 只有推送：账号开关已不参与判定
		t.Fatalf("期望 sent=1（推送），得到 %+v", res)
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

// TestDispatch_PushNoticePayload 提醒类推送的新契约（票 07，spec 4.6
// 拍板 4：正文统一“接入 · 项目 · 短标识”，保留接入名）：标题用类型
// 文案（不再是项目名），正文是三段式来源，深链一律直达提醒详情
// /notices/{id}（不再依赖会话行拼 /sessions/{id}）。旧契约（title=hermes、
// url=/sessions/{id}）随本票作废，本用例随之改写。
func TestDispatch_PushNoticePayload(t *testing.T) {
	h := newHarness(t)
	pushOnly(h)
	h.ntcs.byID[testNotice] = &model.NoticeNotificationMeta{
		Title: "hermes", Kind: model.NoticeKindTurnFinished, SessionID: testSession,
		TokenName: "工作笔记本", ProjectName: "hermes", ShortKey: "a1b2",
	}
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueNoticeNotification(context.Background(), testUser, testNotice); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	if res.Sent != 1 {
		t.Fatalf("提醒通知默认立即送出（只推送）: %+v", res)
	}
	var payload map[string]any
	if err := json.Unmarshal(h.push.sent[len(h.push.sent)-1].payload, &payload); err != nil {
		t.Fatalf("载荷不是合法 JSON: %v", err)
	}
	if len(payload) != 3 || payload["title"] == nil || payload["body"] == nil || payload["url"] == nil {
		t.Fatalf("载荷键不是封闭的三键集合: %v", payload)
	}
	if payload["title"] != model.NoticeTitleFallback {
		t.Fatalf("标题应是类型文案 %q（不是提醒标题 %q）: %v", model.NoticeTitleFallback, "hermes", payload["title"])
	}
	if payload["body"] != "工作笔记本 · hermes · a1b2" {
		t.Fatalf("正文应是“接入 · 项目 · 短标识”: %v", payload["body"])
	}
	if payload["url"] != "/notices/"+testNotice {
		t.Fatalf("深链应直达提醒详情: %v", payload["url"])
	}
}

func TestDispatch_PushSubscriptionGoneDisables(t *testing.T) {
	h := newHarness(t)
	pushOnly(h)
	h.push.gone = map[string]bool{"https://push.example/abc": true}
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueNoticeNotification(context.Background(), testUser, testNotice); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	// 没有 email 行；推送全 gone 按重试语义留在 pending（第一次失败不计
	// Failed），订阅已标禁用。
	if res.Sent != 0 || res.Failed != 0 {
		t.Fatalf("首次全 gone 应留待重试: %+v", res)
	}
	if len(h.subs.disabled) != 1 || h.subs.disabled[0] != "https://push.example/abc" {
		t.Fatalf("gone 的订阅应被禁用: %v", h.subs.disabled)
	}
	if len(h.subs.disabled) != 1 || h.subs.disabled[0] != "https://push.example/abc" {
		t.Fatalf("gone 的订阅应被禁用: %v", h.subs.disabled)
	}
}

func TestDispatch_PushIgnoresAccountToggle(t *testing.T) {
	// 手机上关掉开关不再影响电脑（ADR-0012）：账号级 notify_push 完全
	// 不参与判定，有订阅就发。
	h := newHarness(t) // 邮件开、推送关（旧语义下推送会被取消）
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueNoticeNotification(context.Background(), testUser, testNotice); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	if res.Sent != 2 {
		t.Fatalf("推送不随账号开关关闭: %+v", res)
	}
	if len(h.push.sent) != 1 || len(h.mail.messages) != 1 {
		t.Fatalf("两个渠道都应送达: %+v", res)
	}
}

func TestDispatch_PushWithoutSubscriptionCancelled(t *testing.T) {
	h := newHarness(t)
	pushOnly(h)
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

func TestEnqueue_NoEmailAndNoSubscription_NoRows(t *testing.T) {
	h := newHarness(t)
	pushOnly(h)
	h.subs.subs[testUser] = nil // 邮件关、没有订阅：两边都无行
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	if len(h.outbox.rows) != 0 {
		t.Fatalf("无邮件渠道且无订阅不应产生行: %d", len(h.outbox.rows))
	}
}

func TestEnqueue_PushRequiresActiveSubscription(t *testing.T) {
	h := newHarness(t)
	pushOnly(h) // 账号开关全关：有订阅照样入队推送行（ADR-0012）
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	if len(h.outbox.rows) != 1 || h.outbox.rows[0].Channel != model.OutboxChannelPush {
		t.Fatalf("有订阅时应有 push 行（与开关无关）: %+v", h.outbox.rows)
	}
}
