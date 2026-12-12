// settings 用例：范围校验（非法字段一次报全）、空 patch 拒绝、
// 部分更新只动给出的字段、审计带字段清单、未知用户 404。
package settings

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/services"
)

// fakeUsers 记录 patch 与返回行。
type fakeUsers struct {
	stored *model.UserSettings
	patch  *model.SettingsPatch
}

func (f *fakeUsers) GetSettingsByUserID(_ context.Context, userID string) (*model.UserSettings, error) {
	if f.stored == nil {
		return nil, model.ErrNotFound
	}
	row := *f.stored
	return &row, nil
}

func (f *fakeUsers) UpdateSettings(_ context.Context, _ string, patch model.SettingsPatch, now time.Time) (*model.UserSettings, error) {
	if f.stored == nil {
		return nil, model.ErrNotFound
	}
	p := patch
	f.patch = &p
	row := *f.stored
	row.UpdatedAt = now
	return &row, nil
}

type fakeAudit struct{ actions []string }

func (f *fakeAudit) Record(_ context.Context, entry model.AuditEntry) error {
	f.actions = append(f.actions, entry.Action)
	return nil
}

func newService() (*Service, *fakeUsers, *fakeAudit) {
	users := &fakeUsers{stored: &model.UserSettings{
		UserID: "u-1", NotifyHourlyCap: model.NotifyHourlyCapDefault,
		GraceSeconds: 15, WaitSeconds: 300,
		PresenceSeconds: 300, FollowupSeconds: 60, InstructionTTLHours: 72, Locale: "zh-CN",
	}}
	audit := &fakeAudit{}
	svc := New(Config{Clock: clock.NewFake(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)), Users: users, Audit: audit})
	return svc, users, audit
}

func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }
func boolPtr(v bool) *bool    { return &v }

func TestUpdate_RangeValidation(t *testing.T) {
	svc, users, _ := newService()
	_, err := svc.Update(context.Background(), "u-1", UpdateInput{
		NotifyHourlyCap:     intPtr(201), // 超上界
		GraceSeconds:        intPtr(121), // 超上界
		WaitSeconds:         intPtr(9),   // 低于下界
		FollowupSeconds:     intPtr(301),
		InstructionTTLHours: intPtr(0),
		DenyMessage:         strPtr(string(make([]rune, 501))),
		Locale:              strPtr("fr-FR"),
	})
	svcErr, ok := err.(*services.Error)
	if !ok || svcErr.Status != 400 || svcErr.Code != model.CodeValidationFailed {
		t.Fatalf("期望 400 validation_failed，得到 %v", err)
	}
	if len(svcErr.Details) != 7 {
		t.Fatalf("七个非法字段应一次报全: %+v", svcErr.Details)
	}

	// presence_seconds 已移除：单独传入也报字段错误。
	_, err = svc.Update(context.Background(), "u-1", UpdateInput{PresenceSeconds: intPtr(300)})
	svcErr, ok = err.(*services.Error)
	if !ok || svcErr.Status != 400 || len(svcErr.Details) != 1 ||
		svcErr.Details[0].Field != "presence_seconds" {
		t.Fatalf("presence_seconds 应被拒绝: %v", err)
	}
	if users.patch != nil {
		t.Fatalf("校验失败不应落库: %+v", users.patch)
	}
}

func TestUpdate_PartialPatchAndAudit(t *testing.T) {
	svc, users, audit := newService()
	row, err := svc.Update(context.Background(), "u-1", UpdateInput{
		NotifyEmail: boolPtr(true),
		WaitSeconds: intPtr(120),
	})
	if err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	if users.patch == nil || users.patch.NotifyEmail == nil || *users.patch.NotifyEmail != true {
		t.Fatalf("notify_email 应落库: %+v", users.patch)
	}
	if users.patch.GraceSeconds != nil {
		t.Fatalf("未给出的字段不应出现在 patch: %+v", users.patch)
	}
	if row.UserID != "u-1" || !row.UpdatedAt.Equal(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("应返回更新后的行: %+v", row)
	}
	if len(audit.actions) != 1 || audit.actions[0] != model.AuditSettingsUpdated {
		t.Fatalf("应写一条 settings.updated: %v", audit.actions)
	}
}

// deny_on_timeout 必须能经 PATCH /settings 更新（票 09 的审批卡提示依赖
// 该开关）：此前 buildPatch 漏拷贝这一项，接口 200 但字段静默不落库——
// 单字段更新还会误触发“没有任何字段”的 400。
func TestUpdate_DenyOnTimeoutLands(t *testing.T) {
	svc, users, _ := newService()
	row, err := svc.Update(context.Background(), "u-1", UpdateInput{
		DenyOnTimeout: boolPtr(true),
	})
	if err != nil {
		t.Fatalf("deny_on_timeout 更新不应被拒: %v", err)
	}
	if users.patch == nil || users.patch.DenyOnTimeout == nil || *users.patch.DenyOnTimeout != true {
		t.Fatalf("deny_on_timeout 应出现在 patch: %+v", users.patch)
	}
	_ = row
}

func TestUpdate_EmptyPatchRejected(t *testing.T) {
	svc, _, _ := newService()
	_, err := svc.Update(context.Background(), "u-1", UpdateInput{})
	svcErr, ok := err.(*services.Error)
	if !ok || svcErr.Status != 400 {
		t.Fatalf("空 patch 应 400: %v", err)
	}
}

// 一轮结束提醒的在场阈值（票 14）：PATCH 支持该字段（0 合法 = 全部提醒，
// 上界 1440），越界 400 报 turn_notice_idle_minutes；单字段更新能落库。
func TestUpdate_TurnNoticeIdleMinutes(t *testing.T) {
	svc, users, _ := newService()
	row, err := svc.Update(context.Background(), "u-1", UpdateInput{
		TurnNoticeIdleMinutes: intPtr(0),
	})
	if err != nil {
		t.Fatalf("0（全部提醒）应合法: %v", err)
	}
	if users.patch == nil || users.patch.TurnNoticeIdleMinutes == nil || *users.patch.TurnNoticeIdleMinutes != 0 {
		t.Fatalf("turn_notice_idle_minutes 应落 patch: %+v", users.patch)
	}
	_ = row

	if _, err := svc.Update(context.Background(), "u-1", UpdateInput{
		TurnNoticeIdleMinutes: intPtr(model.TurnNoticeIdleMinutesMax),
	}); err != nil {
		t.Fatalf("上界 %d 应合法: %v", model.TurnNoticeIdleMinutesMax, err)
	}

	_, err = svc.Update(context.Background(), "u-1", UpdateInput{
		TurnNoticeIdleMinutes: intPtr(model.TurnNoticeIdleMinutesMax + 1),
	})
	svcErr, ok := err.(*services.Error)
	if !ok || svcErr.Status != 400 || svcErr.Code != model.CodeValidationFailed {
		t.Fatalf("超上界应 400 validation_failed，得到 %v", err)
	}
	if len(svcErr.Details) != 1 || svcErr.Details[0].Field != "turn_notice_idle_minutes" {
		t.Fatalf("字段明细应为 turn_notice_idle_minutes: %+v", svcErr.Details)
	}
	if users.patch == nil || users.patch.TurnNoticeIdleMinutes == nil ||
		*users.patch.TurnNoticeIdleMinutes != model.TurnNoticeIdleMinutesMax {
		t.Fatalf("被拒的更新不应落库，patch 停留在上次成功的 %d: %+v", model.TurnNoticeIdleMinutesMax, users.patch)
	}
}

// TurnNoticeIdleMinutes 读取阈值（票 14）：行里是什么读什么；行缺失按
// 默认值处理（注册即建行，缺失属于异常兜底，不该把判定挂死）。
func TestTurnNoticeIdleMinutesReader(t *testing.T) {
	svc, users, _ := newService()
	users.stored.TurnNoticeIdleMinutes = 25
	got, err := svc.TurnNoticeIdleMinutes(context.Background(), "u-1")
	if err != nil || got != 25 {
		t.Fatalf("应读到行里的 25，得到 %d, %v", got, err)
	}

	users.stored = nil // 行缺失：默认值兜底
	got, err = svc.TurnNoticeIdleMinutes(context.Background(), "u-x")
	if err != nil || got != model.TurnNoticeIdleMinutesDefault {
		t.Fatalf("行缺失应回默认 %d，得到 %d, %v", model.TurnNoticeIdleMinutesDefault, got, err)
	}
}

func TestGet_UnknownUserNotFound(t *testing.T) {
	svc, users, _ := newService()
	users.stored = nil
	_, err := svc.Get(context.Background(), "u-x")
	svcErr, ok := err.(*services.Error)
	if !ok || svcErr.Status != 404 || svcErr.Code != model.CodeNotFound {
		t.Fatalf("未知用户应 404: %v", err)
	}
}

func TestUpdate_LocaleAndBoundaryAccepted(t *testing.T) {
	svc, users, _ := newService()
	if _, err := svc.Update(context.Background(), "u-1", UpdateInput{
		NotifyHourlyCap:     intPtr(10),
		GraceSeconds:        intPtr(0),
		WaitSeconds:         intPtr(10),
		FollowupSeconds:     intPtr(0),
		InstructionTTLHours: intPtr(720),
		DenyMessage:         strPtr("超时默认拒绝"),
		Locale:              strPtr("en-US"),
		NotifyPush:          boolPtr(true),
	}); err != nil {
		t.Fatalf("边界值应合法: %v", err)
	}
	if users.patch == nil || users.patch.Locale == nil || *users.patch.Locale != "en-US" {
		t.Fatalf("locale 应落库: %+v", users.patch)
	}
}

func TestUpdate_TemplatesEncoded(t *testing.T) {
	svc, users, _ := newService()
	reject := []string{"先不要，改完样式再跑", "这条命令会删库"}
	instruction := []string{"把测试跑一遍"}
	if _, err := svc.Update(context.Background(), "u-1", UpdateInput{
		RejectTemplates:      &reject,
		InstructionTemplates: &instruction,
	}); err != nil {
		t.Fatalf("合法模板应通过: %v", err)
	}
	if users.patch == nil || users.patch.RejectTemplates == nil || users.patch.InstructionTemplates == nil {
		t.Fatalf("模板应进入 patch: %+v", users.patch)
	}
	var gotReject []string
	if err := json.Unmarshal(*users.patch.RejectTemplates, &gotReject); err != nil {
		t.Fatalf("拒绝模板不是合法 JSON: %v", err)
	}
	if len(gotReject) != 2 || gotReject[0] != reject[0] {
		t.Fatalf("拒绝模板编码不对: %v", gotReject)
	}
}

func TestUpdate_TemplateValidation(t *testing.T) {
	tooMany := make([]string, 11)
	for i := range tooMany {
		tooMany[i] = "ok"
	}
	tooLong := []string{strings.Repeat("附", 201)}
	hasEmpty := []string{""}

	cases := []struct {
		name  string
		in    UpdateInput
		field string
	}{
		{name: "超过 10 条", in: UpdateInput{RejectTemplates: &tooMany}, field: "reject_templates"},
		{name: "单条超过 200 字", in: UpdateInput{InstructionTemplates: &tooLong}, field: "instruction_templates"},
		{name: "空条目", in: UpdateInput{RejectTemplates: &hasEmpty}, field: "reject_templates"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, users, _ := newService()
			_, err := svc.Update(context.Background(), "u-1", tc.in)
			svcErr, ok := err.(*services.Error)
			if !ok || svcErr.Status != 400 || svcErr.Code != model.CodeValidationFailed {
				t.Fatalf("期望 400 validation_failed，得到 %v", err)
			}
			if len(svcErr.Details) == 0 || svcErr.Details[0].Field != tc.field {
				t.Fatalf("字段明细不对: %+v", svcErr.Details)
			}
			if users.patch != nil {
				t.Fatalf("非法模板不应落 patch: %+v", users.patch)
			}
		})
	}
}
