package token

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// hook-config 模板的固定值（api.md 第 4 节）。
const (
	// hookTimeoutExtraSeconds：permission-request 与 stop 的超时各在自己的
	// 等待窗口、追问窗口之上加 30 秒。
	hookTimeoutExtraSeconds = 30
	// userPromptSubmitTimeoutSeconds：提交提示词立即返回，25 秒足够。
	userPromptSubmitTimeoutSeconds = 25
	// sessionEndTimeoutSeconds：会话结束只记账，立即回空回应。
	sessionEndTimeoutSeconds = 5
	// tokenPlaceholder 是 Authorization 里的占位符：由页面用创建时拿到的
	// 明文替换。服务端不保存明文，事后无法再生成带 Token 的配置
	// （api.md 第 6 节）。
	tokenPlaceholder = "Bearer __TOKEN__"
	// hookConfigNoTokenNote 说明未指定 token_id 时的语义：返回全部事件，
	// 不按任何 Token 的接入策略过滤。
	hookConfigNoTokenNote = "未指定 token_id：返回全部事件。传入 token_id 可按该 Token 的事件接入策略过滤模板。"
)

// hookConfigEvents 是四组事件的固定清单：键是 hook-config 里的路径段，
// 显示名沿用 Claude Code 的事件名。顺序与 api.md 第 4 节模板一致。
func hookConfigEvents() []model.HookConfigEvent {
	return []model.HookConfigEvent{
		{Key: "user-prompt-submit", Label: "UserPromptSubmit", Required: true},
		{Key: "permission-request", Label: "PermissionRequest", Required: true},
		{Key: "stop", Label: "Stop", Required: true},
		{Key: "session-end", Label: "SessionEnd", Required: true},
	}
}

// hookConfigInstructions 是两段说明文字（api.md 第 6 节）：用户级与项目级
// 配置分别放在哪个文件，以及项目级配置不要放进可提交的文件——模板里
// 带着创建时的 Token 明文，提交出去等于把它公开。
func hookConfigInstructions() model.HookConfigInstructions {
	return model.HookConfigInstructions{
		User: "把上面的 hooks 模板合并进用户级配置文件 ~/.claude/settings.json，" +
			"对你机器上的所有项目生效；把 Authorization 里的 Bearer __TOKEN__ 替换成创建时拿到的明文。",
		Project: "只想在单个项目启用时，把模板合并进该项目目录下的 .claude/settings.local.json" +
			"（个人配置，默认不会被提交）。项目级配置不要放进可提交的文件：模板里带有你的 API Token 明文。",
	}
}

// HookConfig 拼 GET /tokens/hook-config 的回应数据（api.md 第 6 节）：
// 对外地址来自配置，模板与超时值按 api.md 第 4 节生成。指定 token_id 时
// 只包含该 Token 接入的事件，Stop 超时按值守挂起时长计算；未指定时返回
// 全部事件并带一条说明（Note）。
func (s *Service) HookConfig(ctx context.Context, userID, tokenID string) (model.HookConfig, error) {
	settings, err := s.settings.GetSettingsByUserID(ctx, userID)
	if err != nil {
		return model.HookConfig{}, fmt.Errorf("failed to load settings: %w", err)
	}
	events := hookConfigEvents()
	stopTimeout := settings.FollowupSeconds + hookTimeoutExtraSeconds
	note := hookConfigNoTokenNote
	if tokenID != "" {
		tok, err := s.tokens.GetAPITokenByID(ctx, userID, tokenID)
		if err != nil {
			if errors.Is(err, model.ErrNotFound) {
				return model.HookConfig{}, services.NewError(404, model.CodeNotFound, "Token 不存在，或不属于当前用户")
			}
			return model.HookConfig{}, fmt.Errorf("failed to load api token: %w", err)
		}
		policy := tok.Policy()
		filtered := make([]model.HookConfigEvent, 0, len(events))
		for _, ev := range events {
			if policy.EventPolicy[ev.Key] {
				filtered = append(filtered, ev)
			}
		}
		events = filtered
		// 值守开启时 Stop 会挂起最多 stop_hold_seconds：模板超时必须覆盖它。
		if policy.WatchMode {
			stopTimeout = policy.StopHoldSeconds + hookTimeoutExtraSeconds
		}
		note = ""
	}
	timeouts := make(map[string]int, len(events))
	hooks := make(map[string][]model.HookConfigMatcher, len(events))
	base := strings.TrimSuffix(s.publicURL, "/")
	for _, ev := range events {
		timeouts[ev.Key] = hookTimeout(ev.Key, settings, stopTimeout)
		hooks[ev.Label] = []model.HookConfigMatcher{{
			Hooks: []model.HookConfigHook{{
				Type:    "http",
				URL:     base + "/api/v1/hooks/" + ev.Key,
				Headers: map[string]string{"Authorization": tokenPlaceholder},
				Timeout: timeouts[ev.Key],
			}},
		}}
	}
	return model.HookConfig{
		PublicURL:    s.publicURL,
		Note:         note,
		Events:       events,
		Hooks:        hooks,
		Timeouts:     timeouts,
		Instructions: hookConfigInstructions(),
	}, nil
}

// hookTimeout 返回一个事件的 hook 超时：permission-request 是等待窗口加
// 30 秒，stop 由调用方按追问窗口或值守挂起时长给出，其余两个是固定值。
func hookTimeout(key string, settings *model.UserSettings, stopTimeout int) int {
	switch key {
	case "permission-request":
		return settings.WaitSeconds + hookTimeoutExtraSeconds
	case "stop":
		return stopTimeout
	case "user-prompt-submit":
		return userPromptSubmitTimeoutSeconds
	case "session-end":
		return sessionEndTimeoutSeconds
	}
	return 0
}
