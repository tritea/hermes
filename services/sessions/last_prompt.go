// last_prompt.go 是对话读取模型的展示名来源（票 72）：取对话网页行下
// 最近一条真实用户文本消息，经模型层规范化成 last_prompt。纯读；附加
// 查询失败降级为空串并记 Warn，不让列表或详情整体失败。
package sessions

import (
	"context"
	"errors"

	"git.podcode.net/podcode/hermes/model"
)

// LastPromptReader 是最近一条用户文本消息的读取能力（票 72，由
// repository/agentmessage 实现：LastUserMessageText）。
type LastPromptReader interface {
	LastUserMessageText(ctx context.Context, userID, claudeSessionID string) (string, error)
}

// lastPromptOf 从对话的网页行取最近一条用户提问并规范化。没有网页行、
// 尚未同步消息（仓储返回空串）或查询失败都返回空串（界面回退原规则）。
func (s *Service) lastPromptOf(ctx context.Context, userID string, web *model.ClaudeSession) string {
	if web == nil || web.ID == "" || s.lastPrompt == nil {
		return ""
	}
	raw, err := s.lastPrompt.LastUserMessageText(ctx, userID, web.ID)
	if err != nil {
		if !errors.Is(err, model.ErrNotFound) {
			s.log.Warn("failed to load last user message for conversation",
				"user_id", userID, "session_id", web.ID, "err", err)
		}
		return ""
	}
	return model.NormalizeLastPrompt(raw)
}
