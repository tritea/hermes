// 通知策略设置（P2-03）：静默时段格式、时区、静音来源归属的校验矩阵。
package settings

import (
	"context"
	"testing"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/services"
)

// fakeTokens 只按预置集合响应：ID 在集合里即视为属主自己的 Token。
type fakeTokens struct{ ids map[string]bool }

func (f *fakeTokens) GetAPITokenByID(_ context.Context, _ string, tokenID string) (*model.APIToken, error) {
	if f.ids[tokenID] {
		return &model.APIToken{ID: tokenID}, nil
	}
	return nil, model.ErrNotFound
}

func newPolicyService() (*Service, *fakeUsers) {
	users := &fakeUsers{stored: &model.UserSettings{
		UserID: "u-1", NotifyHourlyCap: model.NotifyHourlyCapDefault,
		GraceSeconds: 15, WaitSeconds: 300, FollowupSeconds: 60,
		InstructionTTLHours: 72, Locale: "zh-CN",
		NearTimeoutReminder: true, MutedTokenIDs: "[]",
	}}
	svc := New(Config{
		Clock:  clock.NewFake(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)),
		Users:  users,
		Tokens: &fakeTokens{ids: map[string]bool{"tok-1": true}},
	})
	return svc, users
}

func fieldIssue(t *testing.T, err error) []model.FieldIssue {
	t.Helper()
	if err == nil {
		t.Fatal("期望校验错误，得到 nil")
	}
	se, ok := err.(*services.Error)
	if !ok {
		t.Fatalf("期望带字段明细的校验错误，得到 %v", err)
	}
	return se.Details
}

func TestUpdate_QuietWindowValidation(t *testing.T) {
	svc, _ := newPolicyService()
	cases := []struct {
		name  string
		start string
		end   string
		ok    bool
	}{
		{"normal", "23:00", "08:00", true},
		{"same", "08:00", "08:00", true}, // 起止相同=关闭，交给运行时判定
		{"bad start", "24:00", "08:00", false},
		{"bad end", "23:00", "8:00", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Update(context.Background(), "u-1", UpdateInput{
				QuietStart: strPtr(tc.start), QuietEnd: strPtr(tc.end),
			})
			if tc.ok && err != nil {
				t.Fatalf("期望通过，得到 %v", err)
			}
			if !tc.ok && err == nil {
				t.Fatal("期望校验错误，得到 nil")
			}
		})
	}
}

func TestUpdate_QuietTimezoneValidation(t *testing.T) {
	svc, _ := newPolicyService()
	if _, err := svc.Update(context.Background(), "u-1", UpdateInput{
		QuietStart: strPtr("23:00"), QuietEnd: strPtr("08:00"), QuietTZ: strPtr("Mars/Olympus"),
	}); err == nil {
		t.Fatal("非法时区必须被拒绝")
	}
	if _, err := svc.Update(context.Background(), "u-1", UpdateInput{
		QuietStart: strPtr("23:00"), QuietEnd: strPtr("08:00"), QuietTZ: strPtr("Asia/Tokyo"),
	}); err != nil {
		t.Fatalf("合法时区应当通过: %v", err)
	}
}

func TestUpdate_MutedSourcesOwnership(t *testing.T) {
	svc, users := newPolicyService()
	// 属主自己的 Token：通过，patch 带列表。
	if _, err := svc.Update(context.Background(), "u-1", UpdateInput{
		MutedTokenIDs: &[]string{"tok-1"},
	}); err != nil {
		t.Fatalf("属主 Token 应当通过: %v", err)
	}
	if users.patch == nil || users.patch.MutedTokenIDs == nil {
		t.Fatal("patch 必须带上静音来源列表")
	}
	// 别人的 Token：字段错误。
	_, err := svc.Update(context.Background(), "u-1", UpdateInput{
		MutedTokenIDs: &[]string{"tok-other"},
	})
	issues := fieldIssue(t, err)
	if len(issues) != 1 || issues[0].Field != "muted_token_ids" {
		t.Fatalf("期望 muted_token_ids 字段错误，得到 %+v", issues)
	}
	// 空元素与重复：字段错误。
	for _, list := range [][]string{{""}, {"tok-1", "tok-1"}} {
		_, err := svc.Update(context.Background(), "u-1", UpdateInput{MutedTokenIDs: &list})
		issues := fieldIssue(t, err)
		if len(issues) != 1 || issues[0].Field != "muted_token_ids" {
			t.Fatalf("期望 muted_token_ids 字段错误，得到 %+v", issues)
		}
	}
}

func TestUpdate_NearTimeoutPassThrough(t *testing.T) {
	svc, users := newPolicyService()
	if _, err := svc.Update(context.Background(), "u-1", UpdateInput{
		NearTimeoutReminder: boolPtr(false),
	}); err != nil {
		t.Fatalf("临近超时开关应当通过: %v", err)
	}
	if users.patch == nil || users.patch.NearTimeoutReminder == nil || *users.patch.NearTimeoutReminder {
		t.Fatalf("patch 应带上 near_timeout_reminder=false: %+v", users.patch)
	}
}
