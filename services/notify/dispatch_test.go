// 分发行为用例：假时钟 + 全套假渠道。
package notify

import (
	"context"
	"strings"
	"testing"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/mail"
)

// fakeClock 起一个假时钟（clock.Fake 的测试别名）。
func fakeClock(start time.Time) *clock.Fake { return clock.NewFake(start) }

const (
	testUser    = "u-1"
	testReq     = "r-1"
	testNotice  = "n-1"
	testSession = "s-1"
)

func baseTime() time.Time { return time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC) }

// emailOn 构造邮件开着的设置；push 参数决定推送开关。
func emailOn(push bool) *model.UserSettings {
	return &model.UserSettings{NotifyEmail: true, NotifyPush: push}
}

// harness 是一个用例的全部部件。
type harness struct {
	clk    *clock.Fake
	outbox *fakeOutbox
	set    fakeSettings
	users  fakeUsers
	reqs   fakeRequests
	ntcs   fakeNotices
	mail   *fakeMail
	push   *fakePush
	subs   *fakePushSubs
	audit  *fakeAudit
	svc    *Service
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{
		clk:    fakeClock(baseTime()),
		outbox: &fakeOutbox{},
		set:    fakeSettings{byUser: map[string]*model.UserSettings{testUser: emailOn(false)}},
		users:  fakeUsers{byID: map[string]*model.User{testUser: {ID: testUser, Email: "u@example.test"}}},
		reqs:   fakeRequests{byID: map[string]*model.RequestNotificationMeta{}},
		ntcs:   fakeNotices{byID: map[string]*model.NoticeNotificationMeta{}},
		mail:   &fakeMail{},
		push:   &fakePush{},
		subs:   &fakePushSubs{subs: map[string][]model.PushSubscription{}},
		audit:  &fakeAudit{},
	}
	h.reqs.byID[testReq] = &model.RequestNotificationMeta{
		Status: model.RequestStatusPending, ToolName: "Bash",
		Summary: "npm install left-pad", TokenName: "工作笔记本",
	}
	h.ntcs.byID[testNotice] = &model.NoticeNotificationMeta{Title: "hermes", Kind: model.NoticeKindTurnFinished, SessionID: testSession}
	h.subs.subs[testUser] = []model.PushSubscription{{
		ID: "s-1", UserID: testUser, Endpoint: "https://push.example/abc",
		P256DH: "p256dh", Auth: "auth",
	}}
	h.svc = New(Config{
		Clock: h.clk, Outbox: h.outbox, Settings: h.set, Users: h.users,
		Requests: h.reqs, Notices: h.ntcs, PushSubs: h.subs,
		Mail: h.mail, Push: h.push, PushEnabled: true,
		PublicURL: "https://hermes.test/", Audit: h.audit,
	})
	return h
}

func TestDispatch_EmailAfterGrace(t *testing.T) {
	h := newHarness(t)
	h.clk.Advance(1 * time.Second) // 请求创建于此刻，grace_until 在 15 秒后
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now().Add(15*time.Second)); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	// 宽限期内分发：not_before 未到，不发。
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil || res.Total() != 0 {
		t.Fatalf("宽限期内不该发送: %+v %v", res, err)
	}
	if len(h.mail.messages) != 0 {
		t.Fatalf("宽限期内不该有邮件: %d", len(h.mail.messages))
	}
	// 推进过 not_before 再分发：发出（重启后 pending 的行同样由这里接手）。
	h.clk.Advance(20 * time.Second)
	res, err = h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	if res.Sent != 2 {
		t.Fatalf("期望 sent=2（邮件+推送），得到 %+v", res)
	}
	if len(h.mail.messages) != 1 {
		t.Fatalf("期望 1 封邮件，得到 %d", len(h.mail.messages))
	}
	msg := h.mail.messages[0]
	if msg.To != "u@example.test" || msg.Subject != mail.SubjectRequestPending {
		t.Fatalf("邮件主题或收件人不对: %+v", msg)
	}
	// 断言：正文含工具名、摘要与链接；不含摘要之外的工具输入。
	for _, want := range []string{"工作笔记本", "Bash", "npm install left-pad", "https://hermes.test/requests/" + testReq} {
		if !strings.Contains(msg.Body, want) {
			t.Fatalf("邮件缺 %q\n%s", want, msg.Body)
		}
	}
	for _, banned := range []string{"--infer-cli-flags", "full tool_input", "content"} {
		if strings.Contains(msg.Body, banned) {
			t.Fatalf("邮件含敏感字样 %q\n%s", banned, msg.Body)
		}
	}
	row, _ := h.outbox.byID(h.outbox.rows[0].ID)
	if row.Status != model.OutboxStatusSent || row.Attempts != 1 || row.SentAt == nil {
		t.Fatalf("行终态不对: %+v", row)
	}
}

func TestDispatch_EmailResolvedBeforeGraceCancelled(t *testing.T) {
	h := newHarness(t)
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now().Add(15*time.Second)); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	// 用户在宽限期内决策：请求转终态。
	h.reqs.byID[testReq].Status = model.RequestStatusApproved
	h.clk.Advance(20 * time.Second)
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	if res.Cancelled != 2 || len(h.mail.messages) != 0 {
		t.Fatalf("宽限期内已解决的请求应取消通知: %+v mail=%d", res, len(h.mail.messages))
	}
	row, _ := h.outbox.byID(h.outbox.rows[0].ID)
	if row.Status != model.OutboxStatusCancelled || !strings.Contains(row.LastError, "resolved") {
		t.Fatalf("行应为 cancelled 带原因: %+v", row)
	}
}

func TestDispatch_SendFailureRetriesThenFails(t *testing.T) {
	h := newHarness(t)
	h.mail.failN = 99 // 永远失败
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	h.clk.Advance(5 * time.Second)
	if _, err := h.svc.DispatchOnce(context.Background()); err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	row, _ := h.outbox.byID(h.outbox.rows[0].ID)
	if row.Status != model.OutboxStatusPending || row.Attempts != 1 {
		t.Fatalf("第一次失败应留在 pending: %+v", row)
	}
	if !row.NotBefore.After(h.clk.Now()) {
		t.Fatalf("重试时间应后移: %+v", row)
	}
	// 推进到重试点：第二次失败，仍在 pending。
	h.clk.Advance(2 * time.Minute)
	if _, err := h.svc.DispatchOnce(context.Background()); err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	row, _ = h.outbox.byID(row.ID)
	if row.Status != model.OutboxStatusPending || row.Attempts != 2 {
		t.Fatalf("第二次失败应仍在 pending: %+v", row)
	}
	// 第三次：到上限，failed 终态。
	h.clk.Advance(3 * time.Minute)
	if _, err := h.svc.DispatchOnce(context.Background()); err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	row, _ = h.outbox.byID(row.ID)
	if row.Status != model.OutboxStatusFailed || row.Attempts != 3 || row.LastError == "" {
		t.Fatalf("重试用尽应 failed: %+v", row)
	}
}

func TestDispatch_ThrottleSuppressedWithAudit(t *testing.T) {
	h := newHarness(t)
	// 预置 30 条该渠道一小时内已发出的行。
	now := h.clk.Now()
	for i := 0; i < model.NotificationThrottlePerHour; i++ {
		at := now.Add(-time.Duration(i+1) * time.Minute)
		h.outbox.rows = append(h.outbox.rows, model.NotificationOutbox{
			ID: oidN(i), UserID: testUser, Channel: model.OutboxChannelEmail,
			Kind: model.OutboxKindRequestPending, Status: model.OutboxStatusSent,
			SentAt: &at, NotBefore: at, CreatedAt: at,
		})
	}
	h.clk.Advance(1 * time.Second)
	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	h.clk.Advance(5 * time.Second)
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	if res.Cancelled != 1 || len(h.mail.messages) != 0 {
		t.Fatalf("超节流的行应取消: %+v mail=%d", res, len(h.mail.messages))
	}
	if len(h.audit.entries) != 1 || h.audit.entries[0].Action != model.AuditNotificationSuppressed {
		t.Fatalf("应写一条 notification.suppressed: %+v", h.audit.entries)
	}
	if got := h.audit.entries[0].Meta["channel"]; got != model.OutboxChannelEmail {
		t.Fatalf("审计 meta 缺渠道: %+v", h.audit.entries[0].Meta)
	}
}

func oidN(i int) string { return "out-" + string(rune('a'+i%26)) + time.Duration(i).String() }

// TestDispatch_ThrottleHonorsUserCap 节流阈值读用户设置 notify_hourly_cap：
// 调到 10 时第 11 条被取消，调到 100 时已有 30 条仍照常发送（ADR-0007）。
func TestDispatch_ThrottleHonorsUserCap(t *testing.T) {
	seedSent := func(h *harness, n int) {
		now := h.clk.Now()
		for i := 0; i < n; i++ {
			at := now.Add(-time.Duration(i+1) * time.Minute)
			h.outbox.rows = append(h.outbox.rows, model.NotificationOutbox{
				ID: oidN(i), UserID: testUser, Channel: model.OutboxChannelEmail,
				Kind: model.OutboxKindRequestPending, Status: model.OutboxStatusSent,
				SentAt: &at, NotBefore: at, CreatedAt: at,
			})
		}
	}

	t.Run("custom lower cap suppresses", func(t *testing.T) {
		h := newHarness(t)
		h.set.byUser[testUser].NotifyHourlyCap = 10
		seedSent(h, 10)
		h.clk.Advance(time.Second)
		requireNoErr(t, h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()))
		h.clk.Advance(5 * time.Second)
		res, err := h.svc.DispatchOnce(context.Background())
		requireNoErr(t, err)
		if res.Cancelled != 1 || len(h.mail.messages) != 0 {
			t.Fatalf("上限 10 时第 11 条应被取消: %+v mail=%d", res, len(h.mail.messages))
		}
		if got := h.audit.entries[0].Meta["reason"]; got == nil {
			t.Fatalf("取消应带原因: %+v", h.audit.entries)
		}
	})

	t.Run("custom higher cap allows", func(t *testing.T) {
		h := newHarness(t)
		h.set.byUser[testUser].NotifyHourlyCap = 100
		seedSent(h, model.NotificationThrottlePerHour)
		h.clk.Advance(time.Second)
		requireNoErr(t, h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()))
		h.clk.Advance(5 * time.Second)
		res, err := h.svc.DispatchOnce(context.Background())
		requireNoErr(t, err)
		if res.Sent != 2 || len(h.mail.messages) != 1 {
			t.Fatalf("上限 100 时第 31 条应发送: %+v mail=%d", res, len(h.mail.messages))
		}
	})
}

func requireNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("意外错误: %v", err)
	}
}

// TestDispatch_NoticeEmailSubjectByKind 提醒邮件主题按类型分派（票
// P2-02）：异常结束与本机确认不再套“一轮工作结束”的主题；未知类型用
// 中性主题。
func TestDispatch_NoticeEmailSubjectByKind(t *testing.T) {
	cases := []struct {
		kind    string
		subject string
	}{
		{model.NoticeKindTurnFinished, mail.SubjectNoticeFinished},
		{model.NoticeKindTurnFailed, mail.SubjectNoticeTurnFailed},
		{model.NoticeKindPermissionPromptSeen, mail.SubjectNoticePermissionSeen},
		{"", mail.SubjectNoticeGeneric},
	}
	for _, tc := range cases {
		h := newHarness(t)
		h.ntcs.byID[testNotice] = &model.NoticeNotificationMeta{Title: "标题", Kind: tc.kind}
		h.clk.Advance(1 * time.Second)
		requireNoErr(t, h.svc.EnqueueNoticeNotification(context.Background(), testUser, testNotice))
		h.clk.Advance(5 * time.Second)
		res, err := h.svc.DispatchOnce(context.Background())
		requireNoErr(t, err)
		if res.Sent != 2 || len(h.mail.messages) != 1 {
			t.Fatalf("kind %q 应发送一封: %+v mail=%d", tc.kind, res, len(h.mail.messages))
		}
		if h.mail.messages[0].Subject != tc.subject {
			t.Fatalf("kind %q 的主题应为 %q: %q", tc.kind, tc.subject, h.mail.messages[0].Subject)
		}
	}
}
