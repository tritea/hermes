package token_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	servicestoken "git.podcode.net/podcode/hermes/services/token"
)

func TestHookConfig_MatchesAPISpec(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "u@example.com", "user", model.UserStatusActive, nil)

	cfg, err := h.Svc.HookConfig(ctxIP(), uid, "", nil)
	require.NoError(t, err)

	// public_url 来自配置；未指定 token_id 时带说明。
	assert.Equal(t, testPublicURL, cfg.PublicURL)
	assert.NotEmpty(t, cfg.Note, "未指定 token_id 应带说明")

	// 六组事件（api.md 第 4 节模板的顺序）：四个核心事件必需，两个附加
	// 提醒事件非必需（票 P2-02）。
	require.Len(t, cfg.Events, 6)
	required := make([]string, 0, 4)
	optional := make([]string, 0, 2)
	for _, ev := range cfg.Events {
		if ev.Required {
			required = append(required, ev.Key)
		} else {
			optional = append(optional, ev.Key)
		}
		assert.NotEmpty(t, ev.Label)
	}
	assert.ElementsMatch(t,
		[]string{"user-prompt-submit", "permission-request", "stop", "session-end"}, required)
	assert.ElementsMatch(t, []string{"stop-failure", "notification"}, optional)

	// 默认未勾选：模板只含四个核心事件的 hook 对象。
	require.Len(t, cfg.Hooks, 4)
	for _, ev := range cfg.Events {
		matchers, ok := cfg.Hooks[ev.Label]
		if !ev.Required {
			assert.False(t, ok, "%s 默认未接入，模板不含它", ev.Key)
			continue
		}
		require.Len(t, matchers, 1, "%s 一组", ev.Label)
		require.Len(t, matchers[0].Hooks, 1)
		hook := matchers[0].Hooks[0]
		assert.Equal(t, "http", hook.Type)
		assert.Equal(t, testPublicURL+"/api/v1/hooks/"+ev.Key, hook.URL)
		assert.Equal(t, "Bearer __TOKEN__", hook.Headers["Authorization"])
		assert.Equal(t, cfg.Timeouts[ev.Key], hook.Timeout)
	}

	// 默认设置下的超时值（等待窗口 300、追问窗口 60，各加 30 秒）。
	assert.Equal(t, map[string]int{
		"permission-request": 330,
		"stop":               90,
		"user-prompt-submit": 25,
		"session-end":        5,
	}, cfg.Timeouts)

	// 三段说明文字：用户级、项目级与附加提醒事件的边界（只提醒、不决策）。
	assert.NotEmpty(t, cfg.Instructions.User)
	assert.Contains(t, cfg.Instructions.Project, "项目级配置不要放进可提交的文件")
	assert.Contains(t, cfg.Instructions.Extras, "只提醒")
}

func TestHookConfig_TimeoutsFollowSettings(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "tuned@example.com", "user", model.UserStatusActive, nil)
	// 用户把等待窗口调到 10 秒、追问窗口调到 0 秒。
	require.NoError(t, h.DB.Model(&model.UserSettings{}).
		Where("user_id = ?", uid).
		Updates(map[string]any{"wait_seconds": 10, "followup_seconds": 0}).Error)

	cfg, err := h.Svc.HookConfig(ctxIP(), uid, "", nil)
	require.NoError(t, err)
	assert.Equal(t, 40, cfg.Timeouts["permission-request"], "等待窗口 10 + 30")
	assert.Equal(t, 30, cfg.Timeouts["stop"], "追问窗口 0 + 30")
	assert.Equal(t, 25, cfg.Timeouts["user-prompt-submit"])
	assert.Equal(t, 5, cfg.Timeouts["session-end"])
}

// TestHookConfig_FiltersByTokenPolicy 未接入的事件不出现在模板里；指定
// token_id 时不带“未指定”的说明。
func TestHookConfig_FiltersByTokenPolicy(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "filter@example.com", "user", model.UserStatusActive, nil)
	issued, err := h.Svc.Create(ctxIP(), uid, servicestoken.CreateInput{
		Name:        "只接前两个",
		EventPolicy: map[string]bool{"stop": false, "session-end": false},
	})
	require.NoError(t, err)

	cfg, err := h.Svc.HookConfig(ctxIP(), uid, issued.Token.ID, nil)
	require.NoError(t, err)
	assert.Empty(t, cfg.Note)
	// 菜单里是接入的两个核心事件加两个附加提醒事件（非必需）；模板只含
	// 接入的核心事件——附加事件默认未勾选，不写进 hooks 与 timeouts。
	require.Len(t, cfg.Events, 4)
	var requiredKeys []string
	for _, ev := range cfg.Events {
		if ev.Required {
			requiredKeys = append(requiredKeys, ev.Key)
		} else {
			assert.False(t, ev.Required, "附加事件一律非必需")
		}
	}
	assert.ElementsMatch(t, []string{"permission-request", "user-prompt-submit"}, requiredKeys)
	assert.NotContains(t, cfg.Hooks, "Stop")
	assert.NotContains(t, cfg.Hooks, "SessionEnd")
	assert.NotContains(t, cfg.Timeouts, "stop")
	assert.NotContains(t, cfg.Timeouts, "session-end")
	assert.NotContains(t, cfg.Timeouts, "stop-failure")
	assert.NotContains(t, cfg.Timeouts, "notification")
}

// TestHookConfig_ExtrasEnableTemplateOnly extras 点名的附加提醒事件写进
// 模板（hooks 与 timeouts），超时按票 P2-02 固定：stop-failure 30 秒、
// notification 10 秒；events 清单始终带出两个附加事件（非必需）。
func TestHookConfig_ExtrasEnableTemplateOnly(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "extras@example.com", "user", model.UserStatusActive, nil)

	cfg, err := h.Svc.HookConfig(ctxIP(), uid, "", []string{"stop-failure", "notification"})
	require.NoError(t, err)
	assert.NotEmpty(t, cfg.Note, "未指定 token_id 时仍带说明")
	assert.Contains(t, cfg.Hooks, "StopFailure")
	assert.Contains(t, cfg.Hooks, "Notification")
	assert.Equal(t, 30, cfg.Timeouts["stop-failure"])
	assert.Equal(t, 10, cfg.Timeouts["notification"])
	hook := cfg.Hooks["Notification"][0].Hooks[0]
	assert.Equal(t, testPublicURL+"/api/v1/hooks/notification", hook.URL)

	// 只点名其一：另一个仍不进模板。
	cfg, err = h.Svc.HookConfig(ctxIP(), uid, "", []string{"stop-failure"})
	require.NoError(t, err)
	assert.Contains(t, cfg.Hooks, "StopFailure")
	assert.NotContains(t, cfg.Hooks, "Notification")

	// 附加事件不是 event_policy 的一部分：策略里出现这些键会先被创建
	// 校验拒绝（ValidateAPITokenEventPolicy），模板侧未知键直接忽略。
	cfg, err = h.Svc.HookConfig(ctxIP(), uid, "", []string{"pre-tool-use"})
	require.NoError(t, err)
	assert.NotContains(t, cfg.Hooks, "PreToolUse")
}

// TestHookConfig_UnknownTokenNotFound 别人的 token_id 按 404，不泄露存在性。
func TestHookConfig_UnknownTokenNotFound(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "filter-owner@example.com", "user", model.UserStatusActive, nil)
	other := h.seedUser(t, "filter-other@example.com", "user", model.UserStatusActive, nil)
	_, tok := h.mustCreate(t, uid, "别人的")

	_, err := h.Svc.HookConfig(ctxIP(), other, tok.ID, nil)
	require.Equal(t, 404, statusOf(t, err))
	assert.Equal(t, model.CodeNotFound, codeOf(t, err))
}
