// session_ref.go：会话的标识摘要（spec 4.1，票 02）。同一项目的多个会话
// 默认同名（project_name 取 cwd 末段，title 只在用户改过标题时才有），
// 界面靠“展示名 + 短标识 + 子代理标记”把它们分开。短标识只给人对照：
// 分组、跳转、去重一律用会话行 ID。
package model

import "strings"

// sessionShortKeyLen 是短标识的长度（spec 第 8 节拍板 3：4 位）。
const sessionShortKeyLen = 4

// SessionRef 是会话的标识摘要：会话行 ID、展示名（标题优先，没有标题用
// 项目名）、短标识与子代理标记。会话列表、详情与提醒的 session 块都从
// 它拼（票 02、票 03）。
type SessionRef struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	ShortKey    string `json:"short_key"`
	SubAgent    bool   `json:"sub_agent"`
}

// SessionShortKeyOf 取会话的短标识：子代理行（agent_id 非空）取 agent_id
// 的末 4 个字符，主会话取 session_key 的末 4 个字符；不足 4 位取全长，
// 统一转小写。纯函数：入参不被改动。
func SessionShortKeyOf(sessionKey, agentID string) string {
	key := sessionKey
	if strings.TrimSpace(agentID) != "" {
		key = agentID
	}
	runes := []rune(strings.ToLower(key))
	if len(runes) <= sessionShortKeyLen {
		return string(runes)
	}
	return string(runes[len(runes)-sessionShortKeyLen:])
}

// SessionDisplayNameOf 决定会话的展示名：标题优先（用户在 Claude Code
// 里 /rename 过才有），没有标题（或只有空白）回退项目名（spec 4.1）。
// 纯函数。
func SessionDisplayNameOf(title, projectName string) string {
	if strings.TrimSpace(title) != "" {
		return title
	}
	return projectName
}

// SessionRefOf 从会话行拼标识摘要。纯函数：返回新值，不改入参；属主
// 语义不变——调用方拿到的行已经过属主条件过滤。
func SessionRefOf(s ClaudeSession) SessionRef {
	return SessionRef{
		ID:          s.ID,
		DisplayName: SessionDisplayNameOf(s.Title, s.ProjectName),
		ShortKey:    SessionShortKeyOf(s.SessionKey, s.AgentID),
		SubAgent:    strings.TrimSpace(s.AgentID) != "",
	}
}
