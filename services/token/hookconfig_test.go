package token_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

func TestHookConfig_MatchesAPISpec(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "u@example.com", "user", model.UserStatusActive, nil)

	cfg, err := h.Svc.HookConfig(ctxIP(), uid)
	require.NoError(t, err)

	// public_url 来自配置。
	assert.Equal(t, testPublicURL, cfg.PublicURL)

	// 四组事件（api.md 第 4 节模板的顺序）。
	require.Len(t, cfg.Events, 4)
	keys := make([]string, 0, 4)
	for _, ev := range cfg.Events {
		keys = append(keys, ev.Key)
		assert.True(t, ev.Required, "%s 必需", ev.Key)
		assert.NotEmpty(t, ev.Label)
	}
	assert.ElementsMatch(t,
		[]string{"user-prompt-submit", "permission-request", "stop", "session-end"}, keys)

	// 每个 hook 对象：type、url、Authorization 占位符、timeout。
	require.Len(t, cfg.Hooks, 4)
	for _, ev := range cfg.Events {
		matchers := cfg.Hooks[ev.Label]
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

	// 两段说明文字，含工单要求的那句话。
	assert.NotEmpty(t, cfg.Instructions.User)
	assert.Contains(t, cfg.Instructions.Project, "项目级配置不要放进可提交的文件")
}

func TestHookConfig_TimeoutsFollowSettings(t *testing.T) {
	h := start(t)
	uid := h.seedUser(t, "tuned@example.com", "user", model.UserStatusActive, nil)
	// 用户把等待窗口调到 10 秒、追问窗口调到 0 秒。
	require.NoError(t, h.DB.Model(&model.UserSettings{}).
		Where("user_id = ?", uid).
		Updates(map[string]any{"wait_seconds": 10, "followup_seconds": 0}).Error)

	cfg, err := h.Svc.HookConfig(ctxIP(), uid)
	require.NoError(t, err)
	assert.Equal(t, 40, cfg.Timeouts["permission-request"], "等待窗口 10 + 30")
	assert.Equal(t, 30, cfg.Timeouts["stop"], "追问窗口 0 + 30")
	assert.Equal(t, 25, cfg.Timeouts["user-prompt-submit"])
	assert.Equal(t, 5, cfg.Timeouts["session-end"])
}
