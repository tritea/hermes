// 分发闸门的集成用例（P2-03）：静默时段取消（高风险例外）、静音来源
// 取消。都只影响通知路由，不改请求本身。
package notify

import (
	"context"
	"testing"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

// quietSettings 返回一份在 UTC 23:00-08:00 静默、邮件开着的设置。
func quietSettings() *model.UserSettings {
	return &model.UserSettings{
		NotifyEmail: true, NotifyHourlyCap: 30,
		QuietStart: "23:00", QuietEnd: "08:00", QuietTZ: "UTC",
	}
}

// advanceIntoQuiet 把假时钟推进到当晚 23:30（UTC）。
func advanceIntoQuiet(h *harness) {
	target := time.Date(2026, 6, 1, 23, 30, 0, 0, time.UTC)
	h.clk.Advance(target.Sub(h.clk.Now()))
}

// TestDispatch_QuietHoursCancel 静默时段内请求通知被取消并写审计。
func TestDispatch_QuietHoursCancel(t *testing.T) {
	h := newHarness(t)
	h.set.byUser[testUser] = quietSettings()
	advanceIntoQuiet(h)

	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	if res.Cancelled != 2 || len(h.mail.messages) != 0 {
		t.Fatalf("静默时段应取消且不发信（两渠道各行）: %+v 邮件=%d", res, len(h.mail.messages))
	}
	found := false
	for _, e := range h.audit.entries {
		if e.Action == model.AuditNotificationSuppressed && e.Meta["reason"] == "quiet_hours" {
			found = true
		}
	}
	if !found {
		t.Fatalf("必须留下 quiet_hours 的审计: %+v", h.audit.entries)
	}
}

// TestDispatch_QuietHoursRiskException 高风险请求不受静默限制。
func TestDispatch_QuietHoursRiskException(t *testing.T) {
	h := newHarness(t)
	h.set.byUser[testUser] = quietSettings()
	meta := *h.reqs.byID[testReq]
	meta.RiskFlags = []string{"recursive_delete"}
	h.reqs.byID[testReq] = &meta
	advanceIntoQuiet(h)

	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	if res.Sent != 2 || len(h.mail.messages) != 1 {
		t.Fatalf("高风险请求应照发（两渠道各行）: %+v 邮件=%d", res, len(h.mail.messages))
	}
}

// TestDispatch_MutedSourceCancel 静音来源的通知被取消并写审计。
func TestDispatch_MutedSourceCancel(t *testing.T) {
	h := newHarness(t)
	st := emailOn(false)
	st.MutedTokenIDs = `["tok-muted"]`
	h.set.byUser[testUser] = st
	meta := *h.reqs.byID[testReq]
	meta.TokenID = "tok-muted"
	h.reqs.byID[testReq] = &meta

	if err := h.svc.EnqueueRequestNotification(context.Background(), testUser, testReq, h.clk.Now()); err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	res, err := h.svc.DispatchOnce(context.Background())
	if err != nil {
		t.Fatalf("分发失败: %v", err)
	}
	if res.Cancelled != 2 || len(h.mail.messages) != 0 {
		t.Fatalf("静音来源应取消（两渠道各行）: %+v 邮件=%d", res, len(h.mail.messages))
	}
	found := false
	for _, e := range h.audit.entries {
		if e.Action == model.AuditNotificationSuppressed && e.Meta["reason"] == "muted_source" {
			found = true
		}
	}
	if !found {
		t.Fatalf("必须留下 muted_source 的审计: %+v", h.audit.entries)
	}
}
