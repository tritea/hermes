// 实时图片占位消息的读取（票 54，ADR-0015）：服务器只持有占位（加密的定
// 位与尺寸），图片字节永远不进库。属主条件内建于方法（ADR-0006）：先校验
// 会话行归属，再按 (消息 ID, 会话行, content_type=image) 取行并解密——
// 不存在/不属主/非 image 一律 model.ErrNotFound，不泄露存在性。
package agentmessage

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// GetOwnedImageMessage 取属主会话里的一条 image 占位消息（票 54）：返回行
// 的 text 已解密。会话行不存在或不属该用户、消息不在该行下、或消息的
// content_type 不是 image，都按 model.ErrNotFound 返回（调用方包成 404，
// 不泄露存在性）。
//
// 会话行参数是 claude_sessions 的行 ID（与 messages.append / ListMessages
// 的 claude_session_id 同一语义）：占位里的 sid 是记录文件键，与行 ID 是
// 两回事——定位由取图编排从占位里解析，仓储只按行归属取消息。
func (s *Store) GetOwnedImageMessage(ctx context.Context, userID, sessionRowID, messageID string) (*model.AgentMessage, error) {
	var exists int64
	if err := dbtx.From(ctx, s.db).Model(&model.ClaudeSession{}).
		Where("id = ? AND user_id = ?", sessionRowID, userID).
		Count(&exists).Error; err != nil {
		return nil, fmt.Errorf("failed to check agent session owner: %w", err)
	}
	if exists == 0 {
		return nil, fmt.Errorf("agent session %s 不存在或不属于该用户: %w", sessionRowID, model.ErrNotFound)
	}
	var row model.AgentMessage
	err := dbtx.From(ctx, s.db).
		Where("id = ? AND claude_session_id = ? AND content_type = ?",
			messageID, sessionRowID, model.AgentMessageContentTypeImage).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read agent image message: %w", err)
	}
	text, err := s.codec.OpenAgentMessageText(userID, row.ID, row.Text)
	if err != nil {
		return nil, fmt.Errorf("failed to open agent message text: %w", err)
	}
	row.Text = text
	return &row, nil
}
