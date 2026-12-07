// policy_test.go：值守策略的创建默认值、部分更新与校验（api.md 第 6 节）。
package token_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	servicestoken "git.podcode.net/podcode/hermes/services/token"
)

func TestCreatePolicyDefaults(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "policy-default@example.com", "user", model.UserStatusActive, nil)

	issued, err := h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{Name: "默认策略"})
	require.NoError(t, err)
	assert.False(t, issued.Token.WatchMode, "默认值守关闭")
	assert.Equal(t, model.APITokenStopHoldDefaultSeconds, issued.Token.StopHoldSeconds)
	assert.Equal(t, map[string]bool{
		"permission-request": true,
		"stop":               true,
		"user-prompt-submit": true,
		"session-end":        true,
	}, issued.Token.Policy().EventPolicy)

	items, err := h.Svc.List(ctxIP(), uid)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.False(t, items[0].WatchMode)
	assert.Equal(t, model.APITokenStopHoldDefaultSeconds, items[0].StopHoldSeconds)
}

func TestCreatePolicyCustom(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "policy-create@example.com", "user", model.UserStatusActive, nil)

	watch := true
	hold := 120
	issued, err := h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{
		Name:            "值守机",
		WatchMode:       &watch,
		EventPolicy:     map[string]bool{"stop": false, "session-end": false},
		StopHoldSeconds: &hold,
	})
	require.NoError(t, err)
	assert.True(t, issued.Token.WatchMode)
	assert.Equal(t, 120, issued.Token.StopHoldSeconds)
	assert.Equal(t, map[string]bool{
		"permission-request": true,
		"stop":               false,
		"user-prompt-submit": true,
		"session-end":        false,
	}, issued.Token.Policy().EventPolicy)
}

func TestCreatePolicyValidation(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "policy-create-bad@example.com", "user", model.UserStatusActive, nil)

	low, high := 14, 601
	for _, in := range []servicestoken.CreateInput{
		{Name: "too low", StopHoldSeconds: &low},
		{Name: "too high", StopHoldSeconds: &high},
		{Name: "unknown key", EventPolicy: map[string]bool{"pretooluse": true}},
	} {
		_, err := h.Svc.Create(ctxIP(), uid, in)
		require.Equal(t, 400, statusOf(t, err), in.Name)
		assert.Equal(t, model.CodeValidationFailed, codeOf(t, err), in.Name)
	}
}

func TestUpdatePolicy_PartialAndOwnerScoped(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "policy-update@example.com", "user", model.UserStatusActive, nil)
	other := h.seedUser(t, "policy-other@example.com", "user", model.UserStatusActive, nil)
	_, tok := h.mustCreate(t, uid, "值守机")

	watch := true
	hold := 300
	policy := map[string]bool{"session-end": false}
	row, err := h.Svc.UpdatePolicy(ctxIP(), uid, tok.ID, servicestoken.PolicyInput{
		WatchMode:       &watch,
		EventPolicy:     &policy,
		StopHoldSeconds: &hold,
	})
	require.NoError(t, err)
	assert.True(t, row.WatchMode)
	assert.Equal(t, 300, row.StopHoldSeconds)
	assert.False(t, row.Policy().EventPolicy["session-end"])
	assert.True(t, row.Policy().EventPolicy["stop"], "缺省事件键视为接入")

	// 非属主：404。
	_, err = h.Svc.UpdatePolicy(ctxIP(), other, tok.ID, servicestoken.PolicyInput{WatchMode: &watch})
	require.Equal(t, 404, statusOf(t, err))
	assert.Equal(t, model.CodeNotFound, codeOf(t, err))

	// 空 patch：400。
	_, err = h.Svc.UpdatePolicy(ctxIP(), uid, tok.ID, servicestoken.PolicyInput{})
	require.Equal(t, 400, statusOf(t, err))
	assert.Equal(t, model.CodeValidationFailed, codeOf(t, err))
}

func TestPolicyHelper_MalformedFallsBackToEnabled(t *testing.T) {
	tok := model.APIToken{EventPolicy: "{not json", StopHoldSeconds: 0}
	policy := tok.Policy()
	assert.Equal(t, model.APITokenStopHoldDefaultSeconds, policy.StopHoldSeconds)
	for _, key := range model.APITokenEventKeys {
		assert.True(t, policy.EventPolicy[key], key)
	}
}
