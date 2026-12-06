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
	// stopFailureTimeoutSeconds：异常结束只提醒、不挂起，30 秒足够
	// （票 P2-02）。
	stopFailureTimeoutSeconds = 30
	// notificationTimeoutSeconds：本机确认提醒只提醒、不挂起，10 秒足够
	// （票 P2-02）。
	notificationTimeoutSeconds = 10
	// tokenPlaceholder 是 Authorization 里的占位符：由页面用创建时拿到的
	// 明文替换。服务端不保存明文，事后无法再生成带 Token 的配置
	// （api.md 第 6 节）。
	tokenPlaceholder = "Bearer __TOKEN__"
	// hookConfigNoTokenNote 说明未指定 token_id 时的语义：返回全部事件，
	// 不按任何 Token 的接入策略过滤。
	hookConfigNoTokenNote = "未指定 token_id：返回全部事件。传入 token_id 可按该 Token 的事件接入策略过滤模板。"
)

// hookConfigEvents 是事件的固定清单：键是 hook-config 里的路径段，显示名
// 沿用 Claude Code 的事件名。前四个是核心事件（Token 的 event_policy 管
// 接入，Required: true）；后两个是票 P2-02 的附加提醒事件（Required:
// false）——只提醒、不能远程决策（ADR-0004），不在 event_policy 里，
// 生成的模板只在页面勾选后包含它们。
func hookConfigEvents() []model.HookConfigEvent {
	return []model.HookConfigEvent{
		{Key: "user-prompt-submit", Label: "UserPromptSubmit", Required: true},
		{Key: "permission-request", Label: "PermissionRequest", Required: true},
		{Key: "stop", Label: "Stop", Required: true},
		{Key: "session-end", Label: "SessionEnd", Required: true},
		{Key: "stop-failure", Label: "StopFailure", Required: false},
		{Key: "notification", Label: "Notification", Required: false},
	}
}

// hookConfigInstructions 是 hook-config 页面的说明文字（api.md 第 6 节）：
// 用户级与项目级配置分别放在哪个文件，项目级配置不要放进可提交的文件
// ——模板里带着创建时的 Token 明文，提交出去等于把它公开——以及两个
// 附加提醒事件的边界（Extras）。
func hookConfigInstructions() model.HookConfigInstructions {
	return model.HookConfigInstructions{
		User: "把上面的 hooks 模板合并进用户级配置文件 ~/.claude/settings.json，" +
			"对你机器上的所有项目生效；把 Authorization 里的 Bearer __TOKEN__ 替换成创建时拿到的明文。",
		Project: "只想在单个项目启用时，把模板合并进该项目目录下的 .claude/settings.local.json" +
			"（个人配置，默认不会被提交）。项目级配置不要放进可提交的文件：模板里带有你的 API Token 明文。",
		Extras: "StopFailure 与 Notification 是可选的附加提醒事件：默认不勾选，勾选后才写进上面的模板。" +
			"它们只提醒、不能远程决策——异常结束与本机确认弹窗只会出现在收件箱，Hermes 不会代答。",
	}
}

// HookConfig 拼 GET /tokens/hook-config 的回应数据（api.md 第 6 节）：
// 对外地址来自配置，模板与超时值按 api.md 第 4 节生成。指定 token_id 时
// 核心事件只包含该 Token 接入的，Stop 超时按值守挂起时长计算；extras
// 点名的附加提醒事件（票 P2-02）才写进模板；未指定 token_id 时返回全部
// 核心事件并带一条说明（Note）。events 清单永远带出两个附加事件（标记
// 非必需），供页面渲染勾选项。
func (s *Service) HookConfig(ctx context.Context, userID, tokenID string, extras []string) (model.HookConfig, error) {
	settings, err := s.settings.GetSettingsByUserID(ctx, userID)
	if err != nil {
		return model.HookConfig{}, fmt.Errorf("failed to load settings: %w", err)
	}
	events := hookConfigEvents()
	stopTimeout := settings.FollowupSeconds + hookTimeoutExtraSeconds
	note := hookConfigNoTokenNote
	// menu 是回应里的 events 清单（页面的勾选菜单：核心事件按接入策略，
	// 两个附加事件永远在，标记非必需）；connected 是写进模板的接入集合。
	var menu []model.HookConfigEvent
	var connected []model.HookConfigEvent
	if tokenID != "" {
		tok, err := s.tokens.GetAPITokenByID(ctx, userID, tokenID)
		if err != nil {
			if errors.Is(err, model.ErrNotFound) {
				return model.HookConfig{}, services.NewError(404, model.CodeNotFound, "Token 不存在，或不属于当前用户")
			}
			return model.HookConfig{}, fmt.Errorf("failed to load api token: %w", err)
		}
		policy := tok.Policy()
		menu, connected = splitHookConfigEvents(events, &policy, extras)
		// 值守开启时 Stop 会挂起最多 stop_hold_seconds：模板超时必须覆盖它。
		if policy.WatchMode {
			stopTimeout = policy.StopHoldSeconds + hookTimeoutExtraSeconds
		}
		note = ""
	} else {
		menu, connected = splitHookConfigEvents(events, nil, extras)
	}
	timeouts := make(map[string]int, len(connected))
	hooks := make(map[string][]model.HookConfigMatcher, len(connected))
	base := strings.TrimSuffix(s.publicURL, "/")
	for _, ev := range connected {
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
		Events:       menu,
		Hooks:        hooks,
		Timeouts:     timeouts,
		Instructions: hookConfigInstructions(),
	}, nil
}

// splitHookConfigEvents 把事件清单分成回应菜单与接入集合：核心事件
// （Required）按 Token 的接入策略挑——policy 为 nil 表示未指定 token_id、
// 全部接入；两个附加提醒事件永远进菜单（标记非必需，页面的勾选项），
// 只在 extras 点名才进接入集合——它们不进 event_policy，“接入”只由
// 生成的配置表达。
func splitHookConfigEvents(events []model.HookConfigEvent, policy *model.APITokenPolicy, extras []string) (menu, connected []model.HookConfigEvent) {
	wantExtras := make(map[string]bool, len(extras))
	for _, key := range extras {
		wantExtras[key] = true
	}
	for _, ev := range events {
		if ev.Required {
			if policy == nil || policy.EventPolicy[ev.Key] {
				menu = append(menu, ev)
				connected = append(connected, ev)
			}
			continue
		}
		menu = append(menu, ev)
		if wantExtras[ev.Key] {
			connected = append(connected, ev)
		}
	}
	return menu, connected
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
	case "stop-failure":
		return stopFailureTimeoutSeconds
	case "notification":
		return notificationTimeoutSeconds
	}
	return 0
}
