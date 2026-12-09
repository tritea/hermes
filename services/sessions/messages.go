// 会话消息的读服务（票 01、ADR-0013）：REST 增量拉取代理会话的消息。
// 本包只读：写入侧在 services/agentserver（WS messages.append）。
package sessions

import (
	"context"
	"errors"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// 消息分页的边界：缺省 50 条，上限 200 条。
const (
	MessagesDefaultLimit = 50
	MessagesMaxLimit     = 200
)

// MessageStore 是代理消息的仓储能力，由 repository/agentmessage 实现
// （接口定义在使用方：REST 读取与 WS 写入各自定义自己需要的形状）。
type MessageStore interface {
	ListMessagesBySession(ctx context.Context, userID, claudeSessionID string, after int64, limit int) ([]model.AgentMessage, bool, error)
}

// MessagesInput 是消息增量的查询参数：after 是客户端已有的最大 seq，
// limit 是本页上限（缺省 50，最大 200）。
type MessagesInput struct {
	After int64
	Limit int
}

// Messages 取属主会话的消息：按 seq 升序、返回解密文本与 has_more 标记。
// 会话未知或不属于该用户一律 404（api.md 第 2 节，不泄露存在性）。
func (s *Service) Messages(ctx context.Context, userID, sessionID string, in MessagesInput) ([]model.AgentMessage, bool, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = MessagesDefaultLimit
	}
	if limit > MessagesMaxLimit {
		limit = MessagesMaxLimit
	}
	rows, hasMore, err := s.messages.ListMessagesBySession(ctx, userID, sessionID, in.After, limit)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, false, services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
		}
		return nil, false, err
	}
	return rows, hasMore, nil
}
