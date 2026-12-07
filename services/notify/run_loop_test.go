// 分发循环与其余分支的补齐用例：Run 的假时钟驱动、通知源消失、渠道
// 未知、收件人缺失、推送全部失败、trimSlash 与封顶轮询。
package notify

import (
	"context"
	"strings"
	"testing"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

func TestRun_FakeClockDrivesDispatch(t *testing.T) {
	h := newHarness(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.svc.Run(context.Background())
	}()
	// 入队一条 3 秒后到期的行：Run 的下一跳应对准到期时刻。
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now().Add(3*time.Second)); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for h.mail.sent() == 0 && time.Now().Before(deadline) {
		h.clk.Advance(1 * time.Second)
		time.Sleep(2 * time.Millisecond)
	}
	if n := h.mail.sent(); n != 1 {
		t.Fatalf("Run 循环应把到期的行送出: %d 封", n)
	}
}

func TestDispatch_NoticeGoneCancelled(t *testing.T) {
	h := newHarness(t)
	delete(h.ntcs.byID, testNotice)
	h.outbox.rows = append(h.outbox.rows, model.NotificationOutbox{
		ID: "out-gone", UserID: testUser, Channel: model.OutboxChannelEmail,
		Kind: model.OutboxKindNoticeFinished, RefType: model.OutboxRefTypeNotice,
		RefID: testNotice, NotBefore: h.clk.Now(), Status: model.OutboxStatusPending,
		CreatedAt: h.clk.Now(),
	})
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil || res.Cancelled != 1 {
		t.Fatalf("源已消失的行应取消: %+v %v", res, err)
	}
}

func TestDispatch_RequestGoneCancelled(t *testing.T) {
	h := newHarness(t)
	delete(h.reqs.byID, testReq)
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil || res.Cancelled != 2 {
		t.Fatalf("请求已消失的行应取消: %+v %v", res, err)
	}
}

func TestDispatch_SettingsFailureLeavesRowPending(t *testing.T) {
	h := newHarness(t)
	h.svc = New(Config{
		Clock: h.clk, Outbox: h.outbox, Settings: brokenSettings{}, Users: h.users,
		Requests: h.reqs, Notices: h.ntcs, PushSubs: h.subs,
		Mail: h.mail, Push: h.push, PushEnabled: true,
		PublicURL: "https://hermes.test",
	})
	h.outbox.rows = append(h.outbox.rows, model.NotificationOutbox{
		ID: "out-stuck", UserID: testUser, Channel: model.OutboxChannelEmail,
		Kind: model.OutboxKindNoticeFinished, RefType: model.OutboxRefTypeNotice,
		RefID: testNotice, NotBefore: h.clk.Now(), Status: model.OutboxStatusPending,
		CreatedAt: h.clk.Now(),
	})
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发不应报错: %v", err)
	}
	if res.Total() != 0 {
		t.Fatalf("读不到设置时不动行: %+v", res)
	}
	if h.outbox.rows[0].Status != model.OutboxStatusPending {
		t.Fatalf("行应留在 pending: %+v", h.outbox.rows[0])
	}
}

// brokenSettings 读设置恒失败。
type brokenSettings struct{}

func (brokenSettings) GetSettingsByUserID(context.Context, string) (*model.UserSettings, error) {
	return nil, errBoom
}

func TestDispatch_PushAllFailed(t *testing.T) {
	h := newHarness(t)
	pushOnly(h)
	h.push.failAll = true
	h.outbox.rows = append(h.outbox.rows, model.NotificationOutbox{
		ID: "out-push-fail", UserID: testUser, Channel: model.OutboxChannelPush,
		Kind: model.OutboxKindNoticeFinished, RefType: model.OutboxRefTypeNotice,
		RefID: testNotice, NotBefore: h.clk.Now(), Status: model.OutboxStatusPending,
		CreatedAt: h.clk.Now(),
	})
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发不应报错: %v", err)
	}
	// 首次失败留在 pending（Failed 计数只在终态那次加）：可重试。
	if res.Total() != 0 {
		t.Fatalf("首次失败不应计入终态: %+v", res)
	}
	if h.outbox.rows[0].Status != model.OutboxStatusPending || h.outbox.rows[0].Attempts != 1 {
		t.Fatalf("第一次失败应留在 pending 且记一次尝试: %+v", h.outbox.rows[0])
	}
}

func TestTrimSlash(t *testing.T) {
	if requestLink("https://hermes.test/", "r-1") != "https://hermes.test/requests/r-1" {
		t.Fatalf("带斜杠的 public_url 应规范化")
	}
	if requestLink("https://hermes.test", "r-1") != "https://hermes.test/requests/r-1" {
		t.Fatalf("不带斜杠的 public_url 应拼出同一链接")
	}
	if !strings.HasPrefix(requestLink("https://x.test", "r"), "https://x.test/requests/") {
		t.Fatalf("深链形态不对")
	}
}

// errBoom 是分支用例的通用错误。
var errBoom = errorBoom("boom")

type errorBoom string

func (e errorBoom) Error() string { return string(e) }

func TestDispatch_EmailSendFailureMarksAttempt(t *testing.T) {
	h := newHarness(t)
	h.mail.failN = 1 // 只失败一次：第二次（重试）成功
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	h.clk.Advance(5 * time.Second)
	if _, err := h.svc.DispatchOnce(context.Background()); err != nil {
		t.Fatalf("分发不应报错: %v", err)
	}
	if h.outbox.rows[0].Status != model.OutboxStatusPending || h.outbox.rows[0].Attempts != 1 {
		t.Fatalf("失败一次应留在 pending: %+v", h.outbox.rows[0])
	}
	// 推进过重试等待（1 分钟）：第二次送出。
	h.clk.Advance(2 * time.Minute)
	if _, err := h.svc.DispatchOnce(context.Background()); err != nil {
		t.Fatalf("分发不应报错: %v", err)
	}
	row, _ := h.outbox.byID(h.outbox.rows[0].ID)
	if row.Status != model.OutboxStatusSent || row.Attempts != 2 {
		t.Fatalf("重试后必须送出: %+v", row)
	}
	if len(h.mail.messages) != 1 {
		t.Fatalf("重试只发一封: %d", len(h.mail.messages))
	}
}

func TestDispatch_RecipientMissingLeavesRowPending(t *testing.T) {
	h := newHarness(t)
	delete(h.users.byID, testUser) // 收件人消失：读不到用户，行不动
	h.outbox.rows = append(h.outbox.rows, model.NotificationOutbox{
		ID: "out-nouser", UserID: testUser, Channel: model.OutboxChannelEmail,
		Kind: model.OutboxKindNoticeFinished, RefType: model.OutboxRefTypeNotice,
		RefID: testNotice, NotBefore: h.clk.Now(), Status: model.OutboxStatusPending,
		CreatedAt: h.clk.Now(),
	})
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发不应报错: %v", err)
	}
	if res.Total() != 0 || h.outbox.rows[0].Status != model.OutboxStatusPending {
		t.Fatalf("收件人缺失时不动行: %+v %+v", res, h.outbox.rows[0])
	}
}

func TestEnqueue_SettingsFailureReturnsError(t *testing.T) {
	h := newHarness(t)
	h.svc = New(Config{
		Clock: h.clk, Outbox: h.outbox, Settings: brokenSettings{}, Users: h.users,
		Requests: h.reqs, Notices: h.ntcs, PushSubs: h.subs,
		Mail: h.mail, Push: h.push, PushEnabled: true, PublicURL: "https://hermes.test",
	})
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()); err == nil {
		t.Fatalf("读不到设置时入队应报错")
	}
}
